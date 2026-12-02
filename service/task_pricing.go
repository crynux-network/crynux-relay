package service

import (
	"bytes"
	"context"
	"crynux_relay/config"
	"crynux_relay/models"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"math/big"
	"strings"

	_ "golang.org/x/image/webp"
	"gorm.io/gorm"
)

var ErrInvalidTaskArgs = errors.New("invalid task args")

const (
	defaultSDNumImages          = uint64(1)
	defaultSDImageWidth         = uint64(1024)
	defaultSDImageHeight        = uint64(1024)
	defaultSDSteps              = uint64(30)
	defaultVideoWidth           = uint64(832)
	defaultVideoHeight          = uint64(480)
	defaultVideoSteps           = uint64(30)
	minEstimatedNodeSeconds     = 1.0
	llmInputBytesPerPublicToken = 4
)

type TaskExecutionTimeQuery struct {
	TaskType  models.TaskType
	ModelName string
	DType     string
	// QuantizationConfigHash is the hash of the complete quantization_config.
	QuantizationConfigHash models.Hash32
	MinVRAM                uint64
	GPUName                string
	GPUVRAM                uint64
}

type SDExecutionTimeCoefficients struct {
	OverheadSeconds       float64
	SecondsPerSDPixelStep float64
}

type VideoExecutionTimeCoefficients struct {
	OverheadSeconds     float64
	SecondsPerVideoUnit float64
}

type LLMExecutionTimeCoefficients struct {
	ConstantSeconds       float64
	SecondsPerInputToken  float64
	SecondsPerOutputToken float64
	ModelSwitchSeconds    float64
	SecondsPerImage       float64
	SecondsPerMegapixel   float64
}

type sdPricingTaskConfig struct {
	NumImages   *uint64 `json:"num_images_per_prompt"`
	ImageWidth  *uint64 `json:"image_width"`
	ImageHeight *uint64 `json:"image_height"`
	Steps       *uint64 `json:"steps"`
}

type sdPricingArgs struct {
	TaskConfig *sdPricingTaskConfig `json:"task_config"`
}

type llmPricingGenerationConfig struct {
	MaxNewTokens *uint64 `json:"max_new_tokens"`
}

type llmPricingArgs struct {
	GenerationConfig *llmPricingGenerationConfig `json:"generation_config"`
}

type llmWorkload struct {
	textInputBytes uint64
	imageCount     uint64
	imagePixels    uint64
}

func computeSDPricingUnits(taskArgs string) (uint64, error) {
	var args sdPricingArgs
	if err := json.Unmarshal([]byte(taskArgs), &args); err != nil {
		return 0, fmt.Errorf("%w: parse sd task args: %w", ErrInvalidTaskArgs, err)
	}
	numImages, imageWidth, imageHeight, steps := defaultSDNumImages, defaultSDImageWidth, defaultSDImageHeight, defaultSDSteps
	if args.TaskConfig != nil {
		if args.TaskConfig.NumImages != nil {
			numImages = *args.TaskConfig.NumImages
		}
		if args.TaskConfig.ImageWidth != nil {
			imageWidth = *args.TaskConfig.ImageWidth
		}
		if args.TaskConfig.ImageHeight != nil {
			imageHeight = *args.TaskConfig.ImageHeight
		}
		if args.TaskConfig.Steps != nil {
			steps = *args.TaskConfig.Steps
		}
	}
	if numImages == 0 || imageWidth == 0 || imageHeight == 0 || steps == 0 {
		return 0, fmt.Errorf("%w: sd pixel-step factors must be positive", ErrInvalidTaskArgs)
	}
	if numImages > math.MaxUint64/imageWidth || numImages*imageWidth > math.MaxUint64/imageHeight || numImages*imageWidth*imageHeight > math.MaxUint64/steps {
		return 0, fmt.Errorf("%w: sd pixel-step units overflow uint64", ErrInvalidTaskArgs)
	}
	return numImages * imageWidth * imageHeight * steps, nil
}

type videoPricingTaskConfig struct {
	Width     *uint64 `json:"width"`
	Height    *uint64 `json:"height"`
	NumFrames *uint64 `json:"num_frames"`
	Steps     *uint64 `json:"steps"`
}

type videoPricingArgs struct {
	Image     *string `json:"image"`
	LastImage *string `json:"last_image"`
	Keyframes []struct {
		Image string `json:"image"`
	} `json:"keyframes"`
	References []struct {
		Type string `json:"type"`
		Data string `json:"data"`
	} `json:"references"`
	TaskConfig *videoPricingTaskConfig `json:"task_config"`
}

func decodeDataURLDimensions(dataURL string) (uint64, uint64, error) {
	header, payload, ok := strings.Cut(dataURL, ",")
	if !ok || !strings.HasPrefix(header, "data:image/") || !strings.Contains(header, ";base64") {
		return 0, 0, fmt.Errorf("%w: video image input must be a base64 image data URL", ErrInvalidTaskArgs)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
	if err != nil {
		return 0, 0, fmt.Errorf("%w: decode video image base64: %w", ErrInvalidTaskArgs, err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(decoded))
	if err != nil {
		return 0, 0, fmt.Errorf("%w: read video image dimensions: %w", ErrInvalidTaskArgs, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, fmt.Errorf("%w: video image dimensions must be positive", ErrInvalidTaskArgs)
	}
	return uint64(cfg.Width), uint64(cfg.Height), nil
}

func firstVideoImageDataURL(args *videoPricingArgs) string {
	if args.Image != nil && *args.Image != "" {
		return *args.Image
	}
	if args.LastImage != nil && *args.LastImage != "" {
		return *args.LastImage
	}
	if len(args.Keyframes) > 0 && args.Keyframes[0].Image != "" {
		return args.Keyframes[0].Image
	}
	for _, ref := range args.References {
		if ref.Type == "image" && ref.Data != "" {
			return ref.Data
		}
	}
	return ""
}

func computeVideoPricingUnits(taskArgs string) (uint64, error) {
	var args videoPricingArgs
	if err := json.Unmarshal([]byte(taskArgs), &args); err != nil {
		return 0, fmt.Errorf("%w: parse video task args: %w", ErrInvalidTaskArgs, err)
	}
	width, height := uint64(0), uint64(0)
	numFrames, steps := uint64(models.DefaultVideoNumFrames), defaultVideoSteps
	if args.TaskConfig != nil {
		if args.TaskConfig.Width != nil {
			width = *args.TaskConfig.Width
		}
		if args.TaskConfig.Height != nil {
			height = *args.TaskConfig.Height
		}
		if args.TaskConfig.NumFrames != nil {
			numFrames = *args.TaskConfig.NumFrames
		}
		if args.TaskConfig.Steps != nil {
			steps = *args.TaskConfig.Steps
		}
	}
	if width == 0 || height == 0 {
		if imgURL := firstVideoImageDataURL(&args); imgURL != "" {
			imgW, imgH, err := decodeDataURLDimensions(imgURL)
			if err != nil {
				return 0, err
			}
			if width == 0 {
				width = imgW
			}
			if height == 0 {
				height = imgH
			}
		} else {
			if width == 0 {
				width = defaultVideoWidth
			}
			if height == 0 {
				height = defaultVideoHeight
			}
		}
	}
	if width == 0 || height == 0 || numFrames == 0 || steps == 0 {
		return 0, fmt.Errorf("%w: video workload factors must be positive", ErrInvalidTaskArgs)
	}
	if width > math.MaxUint64/height || width*height > math.MaxUint64/numFrames || width*height*numFrames > math.MaxUint64/steps {
		return 0, fmt.Errorf("%w: video workload units overflow uint64", ErrInvalidTaskArgs)
	}
	return width * height * numFrames * steps, nil
}

func computeLLMMaxNewTokens(taskArgs string) (uint64, error) {
	var args llmPricingArgs
	if err := json.Unmarshal([]byte(taskArgs), &args); err != nil {
		return 0, fmt.Errorf("%w: parse llm task args: %w", ErrInvalidTaskArgs, err)
	}
	if args.GenerationConfig != nil && args.GenerationConfig.MaxNewTokens != nil {
		return *args.GenerationConfig.MaxNewTokens, nil
	}
	return config.GetConfig().Task.Pricing.DefaultLLMMaxNewTokens, nil
}

func computeLLMWorkload(taskArgs string) (llmWorkload, error) {
	decoder := json.NewDecoder(bytes.NewBufferString(taskArgs))
	decoder.UseNumber()
	var args map[string]interface{}
	if err := decoder.Decode(&args); err != nil {
		return llmWorkload{}, fmt.Errorf("%w: parse llm task args: %w", ErrInvalidTaskArgs, err)
	}
	messages, workload, err := stripLLMImagePayloads(args["messages"])
	if err != nil {
		return llmWorkload{}, err
	}
	canonical := map[string]interface{}{
		"messages":      messages,
		"tools":         args["tools"],
		"template_args": args["template_args"],
	}
	encoded, err := json.Marshal(canonical)
	if err != nil {
		return llmWorkload{}, fmt.Errorf("%w: encode canonical llm input: %w", ErrInvalidTaskArgs, err)
	}
	workload.textInputBytes = uint64(len(encoded))
	return workload, nil
}

func stripLLMImagePayloads(value interface{}) (interface{}, llmWorkload, error) {
	switch value := value.(type) {
	case []interface{}:
		result := make([]interface{}, len(value))
		var total llmWorkload
		for i := range value {
			cleaned, workload, err := stripLLMImagePayloads(value[i])
			if err != nil {
				return nil, llmWorkload{}, err
			}
			result[i] = cleaned
			if total.imageCount > math.MaxUint64-workload.imageCount ||
				total.imagePixels > math.MaxUint64-workload.imagePixels {
				return nil, llmWorkload{}, fmt.Errorf("%w: llm image workload overflows uint64", ErrInvalidTaskArgs)
			}
			total.imageCount += workload.imageCount
			total.imagePixels += workload.imagePixels
		}
		return result, total, nil
	case map[string]interface{}:
		result := make(map[string]interface{}, len(value))
		for key, item := range value {
			result[key] = item
		}
		if imageType, _ := value["type"].(string); imageType == "image" {
			rawBase64, ok := value["base64"].(string)
			if !ok {
				return nil, llmWorkload{}, fmt.Errorf("%w: llm image block base64 is not a string", ErrInvalidTaskArgs)
			}
			decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rawBase64))
			if err != nil {
				return nil, llmWorkload{}, fmt.Errorf("%w: decode llm image base64: %w", ErrInvalidTaskArgs, err)
			}
			imageConfig, _, err := image.DecodeConfig(bytes.NewReader(decoded))
			if err != nil {
				return nil, llmWorkload{}, fmt.Errorf("%w: read llm image dimensions: %w", ErrInvalidTaskArgs, err)
			}
			if imageConfig.Width <= 0 || imageConfig.Height <= 0 {
				return nil, llmWorkload{}, fmt.Errorf("%w: llm image dimensions must be positive", ErrInvalidTaskArgs)
			}
			width, height := uint64(imageConfig.Width), uint64(imageConfig.Height)
			if width > math.MaxUint64/height {
				return nil, llmWorkload{}, fmt.Errorf("%w: llm image pixels overflow uint64", ErrInvalidTaskArgs)
			}
			delete(result, "base64")
			return result, llmWorkload{imageCount: 1, imagePixels: width * height}, nil
		}
		var total llmWorkload
		for key, item := range result {
			cleaned, workload, err := stripLLMImagePayloads(item)
			if err != nil {
				return nil, llmWorkload{}, err
			}
			result[key] = cleaned
			if total.imageCount > math.MaxUint64-workload.imageCount ||
				total.imagePixels > math.MaxUint64-workload.imagePixels {
				return nil, llmWorkload{}, fmt.Errorf("%w: llm image workload overflows uint64", ErrInvalidTaskArgs)
			}
			total.imageCount += workload.imageCount
			total.imagePixels += workload.imagePixels
		}
		return result, total, nil
	default:
		return value, llmWorkload{}, nil
	}
}

func computeLLMInputBytes(taskArgs string) (uint64, error) {
	workload, err := computeLLMWorkload(taskArgs)
	return workload.textInputBytes, err
}

func computeEstimatedNodeSeconds(task *models.InferenceTask, parameters executionParameters, modelSwitch ...bool) (float64, error) {
	switch task.TaskType {
	case models.TaskTypeSD:
		if task.SDUnits == nil {
			return 0, errors.New("sd_units is not set")
		}
		return parameters.sdOverhead + float64(*task.SDUnits)*parameters.sdRate, nil
	case models.TaskTypeVideo:
		if task.VideoUnits == nil {
			return 0, errors.New("video_units is not set")
		}
		return parameters.videoOverhead + float64(*task.VideoUnits)*parameters.videoRate, nil
	case models.TaskTypeLLM:
		if task.LLMTextInputBytes == nil {
			return 0, errors.New("llm_text_input_bytes is not set")
		}
		if task.LLMMaxNewTokens == nil {
			return 0, errors.New("llm_max_new_tokens is not set")
		}
		if task.LLMImageCount == nil {
			return 0, errors.New("llm_image_count is not set")
		}
		if task.LLMImagePixels == nil {
			return 0, errors.New("llm_image_pixels is not set")
		}
		switchWork := 0.0
		if len(modelSwitch) > 0 && modelSwitch[0] {
			switchWork = 1
		}
		return parameters.llm.constantSeconds +
			float64(*task.LLMTextInputBytes)*parameters.llm.secondsPerInputByte +
			float64(*task.LLMMaxNewTokens)*parameters.llm.secondsPerOutputToken +
			switchWork*parameters.llm.modelSwitchSeconds +
			float64(*task.LLMImageCount)*parameters.llm.secondsPerImage +
			(float64(*task.LLMImagePixels)/1_000_000)*parameters.llm.secondsPerMegapixel, nil
	case models.TaskTypeSDFTLora:
		return float64(task.Timeout), nil
	default:
		return 0, fmt.Errorf("unknown task type %d", task.TaskType)
	}
}

func computeTaskVRAMWeight(task *models.InferenceTask) float64 {
	baseVRAM := config.GetConfig().Task.Pricing.BaseVRAM
	var vramDemand uint64
	if len(task.RequiredGPU) > 0 {
		vramDemand = task.RequiredGPUVRAM
	} else {
		vramDemand = task.MinVRAM
	}
	if vramDemand < baseVRAM {
		vramDemand = baseVRAM
	}
	return float64(vramDemand) / float64(baseVRAM)
}

func FreezeTaskModelExecutionConfig(task *models.InferenceTask) error {
	config, err := models.ExtractModelExecutionConfig(task.TaskArgs, task.TaskType)
	if err != nil {
		return fmt.Errorf("%w: extract model execution config: %w", ErrInvalidTaskArgs, err)
	}
	task.ModelName = config.ModelName
	task.DType = config.DType
	return nil
}

func ApplyTaskPricing(task *models.InferenceTask) error {
	if err := FreezeTaskModelExecutionConfig(task); err != nil {
		return err
	}
	switch task.TaskType {
	case models.TaskTypeSD:
		units, err := computeSDPricingUnits(task.TaskArgs)
		if err != nil {
			return err
		}
		task.SDUnits = &units
		task.VideoUnits = nil
		task.LLMInputBytes = nil
		task.LLMTextInputBytes = nil
		task.LLMImageCount = nil
		task.LLMImagePixels = nil
		task.LLMMaxNewTokens = nil
		task.PricingUnits = float64(units)
	case models.TaskTypeVideo:
		units, err := computeVideoPricingUnits(task.TaskArgs)
		if err != nil {
			return err
		}
		task.VideoUnits = &units
		task.SDUnits = nil
		task.LLMInputBytes = nil
		task.LLMTextInputBytes = nil
		task.LLMImageCount = nil
		task.LLMImagePixels = nil
		task.LLMMaxNewTokens = nil
		task.PricingUnits = float64(units)
	case models.TaskTypeLLM:
		workload, err := computeLLMWorkload(task.TaskArgs)
		if err != nil {
			return err
		}
		maxNewTokens, err := computeLLMMaxNewTokens(task.TaskArgs)
		if err != nil {
			return err
		}
		task.LLMInputBytes = &workload.textInputBytes
		task.LLMTextInputBytes = &workload.textInputBytes
		task.LLMImageCount = &workload.imageCount
		task.LLMImagePixels = &workload.imagePixels
		task.LLMMaxNewTokens = &maxNewTokens
		task.SDUnits = nil
		task.VideoUnits = nil
		task.PricingUnits = float64(maxNewTokens)
	case models.TaskTypeSDFTLora:
		task.SDUnits = nil
		task.VideoUnits = nil
		task.LLMInputBytes = nil
		task.LLMTextInputBytes = nil
		task.LLMImageCount = nil
		task.LLMImagePixels = nil
		task.LLMMaxNewTokens = nil
		task.PricingUnits = 0
	default:
		return fmt.Errorf("%w: unknown task type %d", ErrInvalidTaskArgs, task.TaskType)
	}
	var parameters executionParameters
	if task.TaskType == models.TaskTypeSD || task.TaskType == models.TaskTypeLLM || task.TaskType == models.TaskTypeVideo {
		var err error
		parameters, err = getTaskPricingParameters(task)
		if err != nil {
			return err
		}
	}
	estimatedNodeSeconds, err := computeEstimatedNodeSeconds(task, parameters, false)
	if err != nil {
		return err
	}
	if estimatedNodeSeconds < minEstimatedNodeSeconds {
		estimatedNodeSeconds = minEstimatedNodeSeconds
	}
	vramWeight := computeTaskVRAMWeight(task)

	priorityFloat := new(big.Float).Quo(
		new(big.Float).SetInt(&task.TaskFee.Int),
		big.NewFloat(estimatedNodeSeconds*vramWeight),
	)
	priority, _ := priorityFloat.Int(nil)

	task.EstimatedNodeSeconds = estimatedNodeSeconds
	task.VRAMWeight = vramWeight
	task.Priority = models.BigInt{Int: *priority}
	return nil
}

func executionTimeLookupTask(query TaskExecutionTimeQuery) *models.InferenceTask {
	task := &models.InferenceTask{
		TaskType:               query.TaskType,
		ModelName:              models.NormalizeModelName(query.ModelName),
		DType:                  query.DType,
		QuantizationConfigHash: query.QuantizationConfigHash.Bytes(),
	}
	if query.GPUName != "" {
		task.RequiredGPU = models.NormalizeGPUName(query.GPUName)
		task.RequiredGPUVRAM = query.GPUVRAM
	} else {
		task.MinVRAM = query.MinVRAM
	}
	return task
}

// resolveExecutionTimeModelFilesHash resolves the RequiredModelFilesHash of a
// public execution-time query from its model entries without HuggingFace
// requests. An entry without a revision uses the commit selected across online
// nodes. found is false when some entry without a revision is not held by any
// online node.
func resolveExecutionTimeModelFilesHash(
	ctx context.Context,
	db *gorm.DB,
	entries []models.ModelFileEntry,
) (models.Hash32, bool, error) {
	fixed := make([]models.Hash32, 0, len(entries))
	seenSources := make(map[models.Hash32]struct{})
	for _, entry := range entries {
		entry = entry.Normalized()
		if entry.Revision != "" {
			hash, err := entry.ModelFileHash()
			if err != nil {
				return models.Hash32{}, false, err
			}
			fixed = append(fixed, hash)
			continue
		}
		sourceHash, err := entry.ModelFileSourceHash()
		if err != nil {
			return models.Hash32{}, false, err
		}
		if _, seen := seenSources[sourceHash]; seen {
			continue
		}
		seenSources[sourceHash] = struct{}{}
		selected, found, err := SelectNetworkModelFileRevision(ctx, db, entry)
		if err != nil {
			return models.Hash32{}, false, err
		}
		if !found {
			return models.Hash32{}, false, nil
		}
		hash, err := selected.ModelFileHash()
		if err != nil {
			return models.Hash32{}, false, err
		}
		fixed = append(fixed, hash)
	}
	return models.RequiredModelFilesHash(fixed), true, nil
}

func getExecutionTimeParameters(
	ctx context.Context,
	db *gorm.DB,
	query TaskExecutionTimeQuery,
	entries []models.ModelFileEntry,
) (executionParameters, error) {
	task := executionTimeLookupTask(query)
	filesHash, found, err := resolveExecutionTimeModelFilesHash(ctx, db, entries)
	if err != nil {
		return executionParameters{}, err
	}
	if !found {
		return initialExecutionParameters(), nil
	}
	return getTaskPricingParametersWithFilesHash(task, filesHash), nil
}

// GetSDExecutionTimeCoefficients returns the SD coefficients for the model
// execution configuration identified by query and the required model entries.
func GetSDExecutionTimeCoefficients(
	ctx context.Context,
	db *gorm.DB,
	query TaskExecutionTimeQuery,
	entries []models.ModelFileEntry,
) (SDExecutionTimeCoefficients, error) {
	query.TaskType = models.TaskTypeSD
	parameters, err := getExecutionTimeParameters(ctx, db, query, entries)
	if err != nil {
		return SDExecutionTimeCoefficients{}, err
	}
	return SDExecutionTimeCoefficients{
		OverheadSeconds:       parameters.sdOverhead,
		SecondsPerSDPixelStep: parameters.sdRate,
	}, nil
}

// GetVideoExecutionTimeCoefficients returns the video coefficients for the model
// execution configuration identified by query and the required model entries.
func GetVideoExecutionTimeCoefficients(
	ctx context.Context,
	db *gorm.DB,
	query TaskExecutionTimeQuery,
	entries []models.ModelFileEntry,
) (VideoExecutionTimeCoefficients, error) {
	query.TaskType = models.TaskTypeVideo
	parameters, err := getExecutionTimeParameters(ctx, db, query, entries)
	if err != nil {
		return VideoExecutionTimeCoefficients{}, err
	}
	return VideoExecutionTimeCoefficients{
		OverheadSeconds:     parameters.videoOverhead,
		SecondsPerVideoUnit: parameters.videoRate,
	}, nil
}

// GetLLMExecutionTimeCoefficients returns the LLM coefficients for the model
// execution configuration identified by query and the required model entries.
func GetLLMExecutionTimeCoefficients(
	ctx context.Context,
	db *gorm.DB,
	query TaskExecutionTimeQuery,
	entries []models.ModelFileEntry,
) (LLMExecutionTimeCoefficients, error) {
	query.TaskType = models.TaskTypeLLM
	parameters, err := getExecutionTimeParameters(ctx, db, query, entries)
	if err != nil {
		return LLMExecutionTimeCoefficients{}, err
	}
	return LLMExecutionTimeCoefficients{
		ConstantSeconds:       parameters.llm.constantSeconds,
		SecondsPerInputToken:  parameters.llm.secondsPerInputByte * llmInputBytesPerPublicToken,
		SecondsPerOutputToken: parameters.llm.secondsPerOutputToken,
		ModelSwitchSeconds:    parameters.llm.modelSwitchSeconds,
		SecondsPerImage:       parameters.llm.secondsPerImage,
		SecondsPerMegapixel:   parameters.llm.secondsPerMegapixel,
	}, nil
}
