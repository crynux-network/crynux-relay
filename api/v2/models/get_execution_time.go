package models

import (
	"crynux_relay/api/v2/response"
	"crynux_relay/config"
	dbmodels "crynux_relay/models"
	"crynux_relay/service"
	"encoding/json"
	"errors"
	"strings"

	"github.com/gin-gonic/gin"
)

type GetSDExecutionTimeInput struct {
	Model              string  `query:"model" description:"HuggingFace model name"`
	Revision           *string `query:"revision" description:"Optional 40-character commit SHA revision"`
	Components         *string `query:"components" description:"Optional components JSON object"`
	Dtype              *string `query:"dtype" description:"Requested dtype"`
	QuantizationConfig *string `query:"quantization_config" description:"Complete quantization_config as a JSON value"`
	MinVRAM            *uint64 `query:"min_vram" description:"Minimum GPU VRAM in GB"`
	GPUName            *string `query:"gpu_name" description:"Exact GPU name"`
	GPUVRAM            *uint64 `query:"gpu_vram" description:"Exact GPU VRAM in GB"`
}

type GetLLMExecutionTimeInput struct {
	Model              string  `query:"model" description:"HuggingFace model name"`
	Revision           *string `query:"revision" description:"Optional 40-character commit SHA revision"`
	Dtype              *string `query:"dtype" description:"Requested dtype"`
	QuantizationConfig *string `query:"quantization_config" description:"Complete quantization_config as a JSON value"`
	MinVRAM            *uint64 `query:"min_vram" description:"Minimum GPU VRAM in GB"`
	GPUName            *string `query:"gpu_name" description:"Exact GPU name"`
	GPUVRAM            *uint64 `query:"gpu_vram" description:"Exact GPU VRAM in GB"`
}

type GetVideoExecutionTimeInput struct {
	Model              string  `query:"model" description:"HuggingFace model name"`
	Revision           *string `query:"revision" description:"Optional 40-character commit SHA revision"`
	Components         *string `query:"components" description:"Optional components JSON object"`
	Dtype              *string `query:"dtype" description:"Requested dtype"`
	QuantizationConfig *string `query:"quantization_config" description:"Complete quantization_config as a JSON value"`
	MinVRAM            *uint64 `query:"min_vram" description:"Minimum GPU VRAM in GB"`
	GPUName            *string `query:"gpu_name" description:"Exact GPU name"`
	GPUVRAM            *uint64 `query:"gpu_vram" description:"Exact GPU VRAM in GB"`
}

type SDExecutionTimeData struct {
	OverheadSeconds       float64 `json:"overhead_seconds"`
	SecondsPerSDPixelStep float64 `json:"seconds_per_sd_pixel_step"`
}

type VideoExecutionTimeData struct {
	OverheadSeconds     float64 `json:"overhead_seconds"`
	SecondsPerVideoUnit float64 `json:"seconds_per_video_unit"`
}

type LLMExecutionTimeData struct {
	ConstantSeconds       float64 `json:"constant_seconds"`
	SecondsPerInputToken  float64 `json:"seconds_per_input_token"`
	SecondsPerOutputToken float64 `json:"seconds_per_output_token"`
	ModelSwitchSeconds    float64 `json:"model_switch_seconds"`
	SecondsPerImage       float64 `json:"seconds_per_image"`
	SecondsPerMegapixel   float64 `json:"seconds_per_megapixel"`
}

type GetSDExecutionTimeResponse struct {
	response.Response
	Data SDExecutionTimeData `json:"data"`
}

type GetLLMExecutionTimeResponse struct {
	response.Response
	Data LLMExecutionTimeData `json:"data"`
}

type GetVideoExecutionTimeResponse struct {
	response.Response
	Data VideoExecutionTimeData `json:"data"`
}

type executionTimeRequest struct {
	TaskType           dbmodels.TaskType
	Model              string
	Revision           *string
	Components         *string
	Dtype              *string
	QuantizationConfig *string
	MinVRAM            *uint64
	GPUName            *string
	GPUVRAM            *uint64
}

type executionTimeComponentInput struct {
	Format       string         `json:"format"`
	Repo         string         `json:"repo"`
	Revision     *string        `json:"revision"`
	FormatKwargs map[string]any `json:"format_kwargs"`
}

func GetSDExecutionTime(c *gin.Context, in *GetSDExecutionTimeInput) (*GetSDExecutionTimeResponse, error) {
	query, entries, err := parseExecutionTimeQuery(executionTimeRequest{
		TaskType: dbmodels.TaskTypeSD,
		Model:    in.Model, Revision: in.Revision, Components: in.Components,
		Dtype: in.Dtype, QuantizationConfig: in.QuantizationConfig,
		MinVRAM: in.MinVRAM, GPUName: in.GPUName, GPUVRAM: in.GPUVRAM,
	})
	if err != nil {
		return nil, err
	}
	coefficients, err := service.GetSDExecutionTimeCoefficients(c.Request.Context(), config.GetDB(), query, entries)
	if err != nil {
		return nil, response.NewExceptionResponse(err)
	}
	return &GetSDExecutionTimeResponse{
		Data: SDExecutionTimeData{
			OverheadSeconds:       coefficients.OverheadSeconds,
			SecondsPerSDPixelStep: coefficients.SecondsPerSDPixelStep,
		},
	}, nil
}

func GetLLMExecutionTime(c *gin.Context, in *GetLLMExecutionTimeInput) (*GetLLMExecutionTimeResponse, error) {
	query, entries, err := parseExecutionTimeQuery(executionTimeRequest{
		TaskType: dbmodels.TaskTypeLLM,
		Model:    in.Model, Revision: in.Revision,
		Dtype: in.Dtype, QuantizationConfig: in.QuantizationConfig,
		MinVRAM: in.MinVRAM, GPUName: in.GPUName, GPUVRAM: in.GPUVRAM,
	})
	if err != nil {
		return nil, err
	}
	coefficients, err := service.GetLLMExecutionTimeCoefficients(c.Request.Context(), config.GetDB(), query, entries)
	if err != nil {
		return nil, response.NewExceptionResponse(err)
	}
	return &GetLLMExecutionTimeResponse{
		Data: LLMExecutionTimeData{
			ConstantSeconds:       coefficients.ConstantSeconds,
			SecondsPerInputToken:  coefficients.SecondsPerInputToken,
			SecondsPerOutputToken: coefficients.SecondsPerOutputToken,
			ModelSwitchSeconds:    coefficients.ModelSwitchSeconds,
			SecondsPerImage:       coefficients.SecondsPerImage,
			SecondsPerMegapixel:   coefficients.SecondsPerMegapixel,
		},
	}, nil
}

func GetVideoExecutionTime(c *gin.Context, in *GetVideoExecutionTimeInput) (*GetVideoExecutionTimeResponse, error) {
	query, entries, err := parseExecutionTimeQuery(executionTimeRequest{
		TaskType: dbmodels.TaskTypeVideo,
		Model:    in.Model, Revision: in.Revision, Components: in.Components,
		Dtype: in.Dtype, QuantizationConfig: in.QuantizationConfig,
		MinVRAM: in.MinVRAM, GPUName: in.GPUName, GPUVRAM: in.GPUVRAM,
	})
	if err != nil {
		return nil, err
	}
	coefficients, err := service.GetVideoExecutionTimeCoefficients(c.Request.Context(), config.GetDB(), query, entries)
	if err != nil {
		return nil, response.NewExceptionResponse(err)
	}
	return &GetVideoExecutionTimeResponse{
		Data: VideoExecutionTimeData{
			OverheadSeconds:     coefficients.OverheadSeconds,
			SecondsPerVideoUnit: coefficients.SecondsPerVideoUnit,
		},
	}, nil
}

// parseQuantizationConfigHash hashes the canonical JSON of the complete
// quantization_config; a missing config is canonical null.
func parseQuantizationConfigHash(raw *string) (dbmodels.Hash32, error) {
	var cfg any
	if raw != nil && strings.TrimSpace(*raw) != "" {
		decoder := json.NewDecoder(strings.NewReader(*raw))
		decoder.UseNumber()
		if err := decoder.Decode(&cfg); err != nil {
			return dbmodels.Hash32{}, errors.New("must be valid JSON")
		}
		if decoder.More() {
			return dbmodels.Hash32{}, errors.New("must be valid JSON")
		}
	}
	return dbmodels.QuantizationConfigHash(cfg)
}

func parseOptionalCommitRevision(raw *string) (string, error) {
	if raw == nil {
		return "", nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return "", nil
	}
	if !dbmodels.IsCommitSHA(trimmed) {
		return "", errors.New("must be a 40-character hexadecimal commit SHA")
	}
	return dbmodels.NormalizeCommitRevision(trimmed), nil
}

func parseExecutionTimeComponents(raw *string) ([]dbmodels.ModelFileEntry, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	decoder := json.NewDecoder(strings.NewReader(*raw))
	decoder.UseNumber()
	var components map[string]executionTimeComponentInput
	if err := decoder.Decode(&components); err != nil {
		return nil, errors.New("must be a valid JSON object")
	}
	if components == nil || decoder.More() {
		return nil, errors.New("must be a valid JSON object")
	}
	entries := make([]dbmodels.ModelFileEntry, 0, len(components))
	for name, component := range components {
		if strings.TrimSpace(name) == "" || strings.TrimSpace(component.Format) == "" || strings.TrimSpace(component.Repo) == "" {
			return nil, errors.New("each component requires non-empty name, format, and repo")
		}
		revision, err := parseOptionalCommitRevision(component.Revision)
		if err != nil {
			return nil, err
		}
		entries = append(entries, dbmodels.ModelFileEntry{
			SourceType:   dbmodels.ModelSourceTypeHuggingFace,
			Repository:   dbmodels.NormalizeModelName(strings.TrimSpace(component.Repo)),
			Revision:     revision,
			Format:       strings.TrimSpace(component.Format),
			FormatKwargs: component.FormatKwargs,
		})
	}
	return entries, nil
}

func parseExecutionTimeQuery(in executionTimeRequest) (service.TaskExecutionTimeQuery, []dbmodels.ModelFileEntry, error) {
	trimmedModel := strings.TrimSpace(in.Model)
	if trimmedModel == "" {
		return service.TaskExecutionTimeQuery{}, nil, response.NewValidationErrorResponse("model", "required")
	}
	revision, err := parseOptionalCommitRevision(in.Revision)
	if err != nil {
		return service.TaskExecutionTimeQuery{}, nil, response.NewValidationErrorResponse("revision", err.Error())
	}
	componentEntries, err := parseExecutionTimeComponents(in.Components)
	if err != nil {
		return service.TaskExecutionTimeQuery{}, nil, response.NewValidationErrorResponse("components", err.Error())
	}
	quantizationConfigHash, err := parseQuantizationConfigHash(in.QuantizationConfig)
	if err != nil {
		return service.TaskExecutionTimeQuery{}, nil, response.NewValidationErrorResponse("quantization_config", err.Error())
	}

	hasMinVRAM := in.MinVRAM != nil
	gpuName := ""
	if in.GPUName != nil {
		gpuName = strings.TrimSpace(*in.GPUName)
	}
	hasGPUName := gpuName != ""
	hasGPUVRAM := in.GPUVRAM != nil
	if hasMinVRAM && (hasGPUName || hasGPUVRAM) {
		return service.TaskExecutionTimeQuery{}, nil, response.NewValidationErrorResponse("min_vram", "must not be combined with gpu_name or gpu_vram")
	}
	if hasMinVRAM {
		if *in.MinVRAM == 0 {
			return service.TaskExecutionTimeQuery{}, nil, response.NewValidationErrorResponse("min_vram", "must be a positive integer")
		}
	} else {
		if hasGPUName != hasGPUVRAM {
			field := "gpu_name"
			if hasGPUName {
				field = "gpu_vram"
			}
			return service.TaskExecutionTimeQuery{}, nil, response.NewValidationErrorResponse(field, "gpu_name and gpu_vram must be provided together")
		}
		if !hasGPUName {
			return service.TaskExecutionTimeQuery{}, nil, response.NewValidationErrorResponse("min_vram", "required")
		}
		if *in.GPUVRAM == 0 {
			return service.TaskExecutionTimeQuery{}, nil, response.NewValidationErrorResponse("gpu_vram", "must be a positive integer")
		}
	}

	if in.Dtype == nil {
		return service.TaskExecutionTimeQuery{}, nil, response.NewValidationErrorResponse("dtype", "required")
	}
	dtype, err := dbmodels.ParseConcreteTaskDType(*in.Dtype)
	if err != nil {
		return service.TaskExecutionTimeQuery{}, nil, response.NewValidationErrorResponse("dtype", err.Error())
	}

	baseFormat := ""
	if in.TaskType == dbmodels.TaskTypeSD || in.TaskType == dbmodels.TaskTypeVideo {
		baseFormat = dbmodels.ImageBaseModelFormat
	}
	entries := make([]dbmodels.ModelFileEntry, 0, 1+len(componentEntries))
	entries = append(entries, dbmodels.ModelFileEntry{
		SourceType:   dbmodels.ModelSourceTypeHuggingFace,
		Repository:   dbmodels.NormalizeModelName(trimmedModel),
		Revision:     revision,
		Format:       baseFormat,
		FormatKwargs: map[string]any{},
	})
	entries = append(entries, componentEntries...)

	query := service.TaskExecutionTimeQuery{
		TaskType:               in.TaskType,
		ModelName:              trimmedModel,
		DType:                  dtype,
		QuantizationConfigHash: quantizationConfigHash,
	}
	if hasMinVRAM {
		query.MinVRAM = *in.MinVRAM
	} else {
		query.GPUName = gpuName
		query.GPUVRAM = *in.GPUVRAM
	}
	return query, entries, nil
}
