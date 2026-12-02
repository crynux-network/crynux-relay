package service

import (
	"bytes"
	"context"
	"crynux_relay/config"
	"crynux_relay/metrics"
	"crynux_relay/models"
	"database/sql"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"gorm.io/gorm"
)

const testSDPricingTaskArgs = `{"base_model":"model","dtype":"float16","task_config":{"num_images_per_prompt":1,"image_width":512,"image_height":512,"steps":1}}`

const testSDPricingTaskArgs6 = `{"base_model":"model","dtype":"float16","task_config":{"num_images_per_prompt":6,"image_width":512,"image_height":512,"steps":1}}`

const testLLMPricingTaskArgs = `{"model":"qwen/qwen3","dtype":"bfloat16","messages":[{"role":"user","content":"hello"}],"tools":[],"template_args":{},"generation_config":{"max_new_tokens":512}}`

func initTaskPricingTestStore(t *testing.T) {
	t.Helper()
	initServiceTestConfig(t)
	if err := config.GetDB().AutoMigrate(&models.GPUExecutionCalibration{}); err != nil {
		t.Fatalf("migrate gpu calibrations: %v", err)
	}
	if err := InitTaskPricing(context.Background(), config.GetDB()); err != nil {
		t.Fatalf("init task pricing: %v", err)
	}
}

func testSDRate(gpuName string, gpuVram uint64) float64 {
	_, secondsPer512 := testSDCoefficients(gpuName, gpuVram)
	return secondsPer512 / (512 * 512)
}

func testSDCoefficients(gpuName string, gpuVram uint64) (overhead, secondsPer512 float64) {
	for _, cached := range testCalibrations() {
		if cached.record.TaskType == models.TaskTypeSD && cached.record.GPUName == gpuName && cached.record.GPUVram == gpuVram {
			return cached.record.SDOverheadSeconds, cached.record.SecondsPerSDPixelStep * 512 * 512
		}
	}
	return 0, 0
}

func calibrateTestSDSample(t *testing.T, taskID string, units uint64, seconds float64, gpuName string, gpuVram uint64) {
	t.Helper()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	task := &models.InferenceTask{
		TaskIDCommitment: taskID,
		TaskType:         models.TaskTypeSD,
		Status:           models.TaskValidated,
		DType:            "float16",
		TaskArgs:         testSDPricingTaskArgs,
		SDUnits:          &units,
		StartTime:        sql.NullTime{Time: start, Valid: true},
		ScoreReadyTime:   sql.NullTime{Time: start.Add(time.Duration(seconds * float64(time.Second))), Valid: true},
	}
	CaptureTaskExecutionGPUSnapshot(taskID, gpuName, gpuVram)
	if err := CalibrateValidatedSDTask(task); err != nil {
		t.Fatalf("calibrate SD sample: %v", err)
	}
}

func setTestLLMWorkload(task *models.InferenceTask, textInputBytes *uint64) {
	zero := uint64(0)
	task.LLMTextInputBytes = textInputBytes
	task.LLMImageCount = &zero
	task.LLMImagePixels = &zero
}

func calibrateTestLLMSample(t *testing.T, taskID string, inputBytes, completionTokens uint64, seconds float64) models.GPUExecutionCalibration {
	t.Helper()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	task := &models.InferenceTask{
		TaskIDCommitment: taskID,
		TaskType:         models.TaskTypeLLM,
		Status:           models.TaskEndSuccess,
		DType:            "bfloat16",
		TaskArgs:         testLLMPricingTaskArgs,
		LLMInputBytes:    &inputBytes,
		StartTime:        sql.NullTime{Time: start, Valid: true},
		ScoreReadyTime:   sql.NullTime{Time: start.Add(time.Duration(seconds * float64(time.Second))), Valid: true},
	}
	setTestLLMWorkload(task, &inputBytes)
	CaptureTaskExecutionGPUSnapshot(taskID, "A100", 40)
	if err := CalibrateUploadedLLMTask(task, completionTokens); err != nil {
		t.Fatalf("calibrate LLM sample: %v", err)
	}
	for _, cached := range testCalibrations() {
		if cached.record.TaskType == models.TaskTypeLLM && cached.record.GPUName == "A100" && cached.record.GPUVram == 40 {
			return cached.record
		}
	}
	t.Fatal("calibration record not found")
	return models.GPUExecutionCalibration{}
}

func TestComputeSDPricingUnitsDefaults(t *testing.T) {
	units, err := computeSDPricingUnits(`{}`)
	if err != nil {
		t.Fatalf("compute sd pricing units: %v", err)
	}
	if units != 1*1024*1024*30 {
		t.Fatalf("expected default pixel-step units, got %d", units)
	}
}

func TestComputeSDPricingUnitsExplicitValues(t *testing.T) {
	units, err := computeSDPricingUnits(`{"task_config":{"num_images_per_prompt":2,"image_width":1024,"image_height":1024,"steps":20}}`)
	if err != nil {
		t.Fatalf("compute sd pricing units: %v", err)
	}
	if units != 2*1024*1024*20 {
		t.Fatalf("expected exact pixel-step units, got %d", units)
	}
}

func TestComputeSDPricingUnitsPartialConfigUsesDefaults(t *testing.T) {
	units, err := computeSDPricingUnits(`{"task_config":{"num_images_per_prompt":1}}`)
	if err != nil {
		t.Fatalf("compute sd pricing units: %v", err)
	}
	if units != 1*1024*1024*30 {
		t.Fatalf("expected default dimensions and steps, got %d", units)
	}
}

func TestComputeLLMPricingUnits(t *testing.T) {
	initTaskPricingTestStore(t)

	units, err := computeLLMMaxNewTokens(`{"generation_config":{"max_new_tokens":512}}`)
	if err != nil {
		t.Fatalf("compute llm pricing units: %v", err)
	}
	if units != 512 {
		t.Fatalf("expected llm units 512, got %d", units)
	}

	units, err = computeLLMMaxNewTokens(`{"generation_config":{"max_new_tokens":null}}`)
	if err != nil {
		t.Fatalf("compute llm pricing units: %v", err)
	}
	if units != 256 {
		t.Fatalf("expected configured default llm units 256, got %d", units)
	}

	units, err = computeLLMMaxNewTokens(`{}`)
	if err != nil {
		t.Fatalf("compute llm pricing units: %v", err)
	}
	if units != 256 {
		t.Fatalf("expected configured default llm units 256, got %d", units)
	}
}

func TestComputeLLMInputBytesCanonical(t *testing.T) {
	first := `{"model":"ignored","messages":[{"content":"hello","role":"user"}],"tools":[{"function":{"name":"f","parameters":{"b":2,"a":1}},"type":"function"}],"template_args":{"z":2,"a":1},"generation_config":{"max_new_tokens":10}}`
	second := `{
		"generation_config":{"max_new_tokens":999},
		"template_args":{"a":1,"z":2},
		"tools":[{"type":"function","function":{"parameters":{"a":1,"b":2},"name":"f"}}],
		"messages":[{"role":"user","content":"hello"}],
		"model":"different"
	}`
	firstBytes, err := computeLLMInputBytes(first)
	if err != nil {
		t.Fatalf("compute first input bytes: %v", err)
	}
	secondBytes, err := computeLLMInputBytes(second)
	if err != nil {
		t.Fatalf("compute second input bytes: %v", err)
	}
	if firstBytes != secondBytes {
		t.Fatalf("canonical input bytes differ: %d != %d", firstBytes, secondBytes)
	}
}

func TestComputeLLMWorkloadExtractsImageDimensionsAndExcludesPayload(t *testing.T) {
	encodeImage := func(fill color.Color) string {
		t.Helper()
		img := image.NewRGBA(image.Rect(0, 0, 2, 3))
		for y := 0; y < 3; y++ {
			for x := 0; x < 2; x++ {
				img.Set(x, y, fill)
			}
		}
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, img); err != nil {
			t.Fatalf("encode png: %v", err)
		}
		return base64.StdEncoding.EncodeToString(buffer.Bytes())
	}
	taskArgs := func(payload string) string {
		return fmt.Sprintf(`{"messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image","base64":%q}]}],"tools":[],"template_args":{}}`, payload)
	}
	first, err := computeLLMWorkload(taskArgs(encodeImage(color.Black)))
	if err != nil {
		t.Fatalf("compute first workload: %v", err)
	}
	second, err := computeLLMWorkload(taskArgs(encodeImage(color.White)))
	if err != nil {
		t.Fatalf("compute second workload: %v", err)
	}
	if first.imageCount != 1 || first.imagePixels != 6 {
		t.Fatalf("unexpected image workload: %+v", first)
	}
	if first.textInputBytes != second.textInputBytes {
		t.Fatalf("base64 payload changed text bytes: %d != %d", first.textInputBytes, second.textInputBytes)
	}
}

func TestComputeLLMWorkloadRejectsUnreadableImage(t *testing.T) {
	_, err := computeLLMWorkload(`{"messages":[{"role":"user","content":[{"type":"image","base64":"bm90LWEtc3VwcG9ydGVkLWltYWdl"}]}]}`)
	if err == nil {
		t.Fatal("expected unreadable image error")
	}
}

func TestComputeEstimatedNodeSecondsLowerBound(t *testing.T) {
	initTaskPricingTestStore(t)
	task := &models.InferenceTask{TaskType: models.TaskTypeSDFTLora, Timeout: 0}
	if err := ApplyTaskPricing(task); err != nil {
		t.Fatalf("apply task pricing: %v", err)
	}
	if task.EstimatedNodeSeconds != minEstimatedNodeSeconds {
		t.Fatalf("expected lower bound %f, got %f", minEstimatedNodeSeconds, task.EstimatedNodeSeconds)
	}
}

func TestComputeEstimatedNodeSecondsSDFTLoraUsesTimeout(t *testing.T) {
	initTaskPricingTestStore(t)

	task := &models.InferenceTask{TaskType: models.TaskTypeSDFTLora, Timeout: 3600}
	got, err := computeEstimatedNodeSeconds(task, executionParameters{})
	if err != nil {
		t.Fatalf("compute estimated seconds: %v", err)
	}
	if got != 3600 {
		t.Fatalf("expected 3600 seconds, got %f", got)
	}
}

func TestComputeTaskVRAMWeight(t *testing.T) {
	initServiceTestConfig(t)

	// base_vram is 8 in the test config.
	task := &models.InferenceTask{MinVRAM: 24}
	if got := computeTaskVRAMWeight(task); got != 3 {
		t.Fatalf("expected vram weight 3, got %f", got)
	}

	task = &models.InferenceTask{MinVRAM: 4}
	if got := computeTaskVRAMWeight(task); got != 1 {
		t.Fatalf("expected clamped vram weight 1, got %f", got)
	}

	task = &models.InferenceTask{MinVRAM: 4, RequiredGPU: "A100", RequiredGPUVRAM: 40}
	if got := computeTaskVRAMWeight(task); got != 5 {
		t.Fatalf("expected required gpu vram weight 5, got %f", got)
	}
}

func TestApplyTaskPricingComputesPriority(t *testing.T) {
	initTaskPricingTestStore(t)

	fee, ok := new(big.Int).SetString("1000000000000000000", 10)
	if !ok {
		t.Fatal("failed to parse fee")
	}
	task := &models.InferenceTask{
		TaskType: models.TaskTypeSD,
		TaskArgs: testSDPricingTaskArgs6,
		MinVRAM:  16,
		TaskFee:  models.BigInt{Int: *fee},
	}
	if err := ApplyTaskPricing(task); err != nil {
		t.Fatalf("apply task pricing: %v", err)
	}

	if task.SDUnits == nil || *task.SDUnits != 6*512*512 {
		t.Fatalf("expected exact pixel-step units")
	}
	// overhead 30 + 6*512*512 pixel-steps * 10 initial seconds per 512*512 = 90 seconds.
	if task.EstimatedNodeSeconds != 90 {
		t.Fatalf("expected estimated node seconds 90, got %f", task.EstimatedNodeSeconds)
	}
	if task.VRAMWeight != 2 {
		t.Fatalf("expected vram weight 2, got %f", task.VRAMWeight)
	}

	expected := new(big.Int).Div(fee, big.NewInt(180))
	if task.Priority.Int.Cmp(expected) != 0 {
		t.Fatalf("expected priority %s, got %s", expected.String(), task.Priority.String())
	}
}

func TestApplyLLMTaskPricingUsesInputAndOutputWork(t *testing.T) {
	initTaskPricingTestStore(t)
	fee := big.NewInt(1_000_000_000)
	task := &models.InferenceTask{
		TaskType: models.TaskTypeLLM,
		TaskArgs: testLLMPricingTaskArgs,
		MinVRAM:  16,
		TaskFee:  models.BigInt{Int: *fee},
	}
	if err := ApplyTaskPricing(task); err != nil {
		t.Fatalf("apply task pricing: %v", err)
	}
	if task.LLMInputBytes == nil {
		t.Fatal("expected llm_input_bytes")
	}
	if task.LLMMaxNewTokens == nil || *task.LLMMaxNewTokens != 512 {
		t.Fatalf("expected llm_max_new_tokens 512, got %+v", task.LLMMaxNewTokens)
	}
	expected := 30 + float64(*task.LLMInputBytes)*0.0001 + 512*0.1
	if math.Abs(task.EstimatedNodeSeconds-expected) > 1e-9 {
		t.Fatalf("expected %f seconds, got %f", expected, task.EstimatedNodeSeconds)
	}
}

func TestComputeEstimatedNodeSecondsUsesStoredLLMMaxNewTokens(t *testing.T) {
	initTaskPricingTestStore(t)
	input := uint64(100)
	tokens := uint64(512)
	task := &models.InferenceTask{
		TaskType:        models.TaskTypeLLM,
		TaskArgs:        `{"generation_config":{"max_new_tokens":1}}`,
		LLMInputBytes:   &input,
		LLMMaxNewTokens: &tokens,
	}
	zero := uint64(0)
	task.LLMTextInputBytes = &input
	task.LLMImageCount = &zero
	task.LLMImagePixels = &zero
	got, err := computeEstimatedNodeSeconds(task, executionParameters{llm: llmExecutionParameters{
		constantSeconds: 30, secondsPerInputByte: 0.0001, secondsPerOutputToken: 0.1,
	}})
	if err != nil {
		t.Fatalf("compute estimated seconds: %v", err)
	}
	expected := 30 + 100*0.0001 + 512*0.1
	if math.Abs(got-expected) > 1e-9 {
		t.Fatalf("expected stored max_new_tokens estimate %f, got %f", expected, got)
	}
}

func TestCalibrateUploadedLLMTaskRequiresTerminalSuccessStatus(t *testing.T) {
	initTaskPricingTestStore(t)
	key := gpuCalibrationKey{taskType: models.TaskTypeLLM, name: "A100", vram: 40, dtype: "bfloat16", requiredModelFilesHash: models.RequiredModelFilesHash(nil)}
	storeTestCalibration(key, &cachedGPUCalibration{record: models.GPUExecutionCalibration{
		TaskType:                 models.TaskTypeLLM,
		GPUName:                  "A100",
		GPUVram:                  40,
		DType:                    "bfloat16",
		LLMConstantSeconds:       30,
		LLMSecondsPerInputByte:   0.0001,
		LLMSecondsPerOutputToken: 0.1,
	}})

	input := uint64(100)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	task := &models.InferenceTask{
		TaskIDCommitment: "llm-status-gate",
		TaskType:         models.TaskTypeLLM,
		Status:           models.TaskValidated,
		DType:            "bfloat16",
		TaskArgs:         testLLMPricingTaskArgs,
		LLMInputBytes:    &input,
		StartTime:        sql.NullTime{Time: start, Valid: true},
		ScoreReadyTime:   sql.NullTime{Time: start.Add(20 * time.Second), Valid: true},
	}
	setTestLLMWorkload(task, &input)
	CaptureTaskExecutionGPUSnapshot(task.TaskIDCommitment, "A100", 40)
	if err := CalibrateUploadedLLMTask(task, 10); err != nil {
		t.Fatalf("calibrate with non-terminal status: %v", err)
	}
	samplesBefore := testCalibration(t, key).record.LLMSuccessSamples
	if samplesBefore != 0 {
		t.Fatalf("expected no calibration before EndSuccess, got %d samples", samplesBefore)
	}

	task.Status = models.TaskEndSuccess
	if err := CalibrateUploadedLLMTask(task, 10); err != nil {
		t.Fatalf("calibrate after EndSuccess: %v", err)
	}
	samplesAfter := testCalibration(t, key).record.LLMSuccessSamples
	if samplesAfter != 1 {
		t.Fatalf("expected calibration after EndSuccess memory status, got %d samples", samplesAfter)
	}
}

func TestCalibrateValidatedSDTaskFitsOverheadAndRateFromTwoWorkloads(t *testing.T) {
	initTaskPricingTestStore(t)
	small := uint64(512 * 512)
	large := uint64(25 * 512 * 512)
	for i := 0; i < 40; i++ {
		calibrateTestSDSample(t, fmt.Sprintf("sd-small-%d", i), small, 60, "A100", 40)
		calibrateTestSDSample(t, fmt.Sprintf("sd-large-%d", i), large, 540, "A100", 40)
	}
	overhead, secondsPer512 := testSDCoefficients("A100", 40)
	if math.Abs(overhead-40) > 5 {
		t.Fatalf("expected overhead near 40, got %f", overhead)
	}
	if math.Abs(secondsPer512-20) > 5 {
		t.Fatalf("expected 512x512 rate near 20, got %f", secondsPer512)
	}
}

func TestCalibrateValidatedSDTaskTracksDurationWithSingleWorkload(t *testing.T) {
	initTaskPricingTestStore(t)
	units := uint64(6 * 512 * 512)
	calibrateTestSDSample(t, "sd-short", units, 10, "A100", 40)
	overhead, secondsPer512 := testSDCoefficients("A100", 40)
	predicted := overhead + 6*secondsPer512
	if predicted > 80 {
		t.Fatalf("expected prediction to move toward 10s sample, got %f (overhead=%f rate512=%f)", predicted, overhead, secondsPer512)
	}
}

func TestTaskPricingAggregationUsesSimpleGPUAverageOfReadyRecords(t *testing.T) {
	initTaskPricingTestStore(t)
	emptyFilesHash := models.RequiredModelFilesHash(nil)
	for _, record := range []models.GPUExecutionCalibration{
		{
			TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 40, ModelName: "model", DType: "float16",
			RequiredModelFilesHash: emptyFilesHash.Bytes(),
			SDOverheadSeconds:      30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 10.0 / (512 * 512), SDSuccessSamples: 100,
		},
		{
			TaskType: models.TaskTypeSD, GPUName: "B", GPUVram: 80, ModelName: "model", DType: "float16",
			RequiredModelFilesHash: emptyFilesHash.Bytes(),
			SDOverheadSeconds:      30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 30.0 / (512 * 512), SDSuccessSamples: 10,
		},
		{
			TaskType: models.TaskTypeSD, GPUName: "Unready", GPUVram: 80, ModelName: "model", DType: "float16",
			RequiredModelFilesHash: emptyFilesHash.Bytes(),
			SDOverheadSeconds:      30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 500.0 / (512 * 512), SDSuccessSamples: 2,
		},
	} {
		storeTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record})
	}
	task := &models.InferenceTask{
		TaskType: models.TaskTypeSD,
		TaskArgs: testSDPricingTaskArgs,
		MinVRAM:  32,
	}
	if err := ApplyTaskPricing(task); err != nil {
		t.Fatalf("apply task pricing: %v", err)
	}
	if math.Abs(task.EstimatedNodeSeconds-50) > 1e-9 {
		t.Fatalf("expected simple average estimate 50, got %f", task.EstimatedNodeSeconds)
	}
}

func TestRequiredGPUUsesExactParametersWithoutAggregateKey(t *testing.T) {
	initTaskPricingTestStore(t)
	emptyFilesHash := models.RequiredModelFilesHash(nil)
	for _, record := range []models.GPUExecutionCalibration{
		{
			TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 40, ModelName: "model", DType: "float16",
			RequiredModelFilesHash: emptyFilesHash.Bytes(),
			SDOverheadSeconds:      30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 20.0 / (512 * 512), SDSuccessSamples: 10,
		},
		{
			TaskType: models.TaskTypeSD, GPUName: "B", GPUVram: 40, ModelName: "model", DType: "float16",
			RequiredModelFilesHash: emptyFilesHash.Bytes(),
			SDOverheadSeconds:      30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 90.0 / (512 * 512), SDSuccessSamples: 10,
		},
	} {
		putTestCalibration(record)
	}
	task := &models.InferenceTask{
		TaskType:        models.TaskTypeSD,
		TaskArgs:        testSDPricingTaskArgs,
		ModelName:       "model",
		DType:           "float16",
		RequiredGPU:     "A",
		RequiredGPUVRAM: 40,
	}
	if err := ApplyTaskPricing(task); err != nil {
		t.Fatalf("apply task pricing: %v", err)
	}
	if math.Abs(task.EstimatedNodeSeconds-50) > 1e-9 {
		t.Fatalf("expected exact ready record estimate 50, got %f", task.EstimatedNodeSeconds)
	}
	if testAggregateCount() != 0 {
		t.Fatal("required GPU task created an aggregate pricing key")
	}
}

func TestRequiredGPUWithoutExactReadyRecordUsesInitial(t *testing.T) {
	initTaskPricingTestStore(t)
	emptyFilesHash := models.RequiredModelFilesHash(nil)
	for _, record := range []models.GPUExecutionCalibration{
		{
			TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 40, ModelName: "model", DType: "float16",
			RequiredModelFilesHash: emptyFilesHash.Bytes(),
			SDOverheadSeconds:      1, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 1.0 / (512 * 512), SDSuccessSamples: 2,
		},
		{
			TaskType: models.TaskTypeSD, GPUName: "B", GPUVram: 40, ModelName: "model", DType: "float16",
			RequiredModelFilesHash: emptyFilesHash.Bytes(),
			SDOverheadSeconds:      30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 20.0 / (512 * 512), SDSuccessSamples: 10,
		},
	} {
		putTestCalibration(record)
	}
	initial := initialExecutionParameters()
	parameters := mustPricingParameters(t, &models.InferenceTask{
		TaskType: models.TaskTypeSD, ModelName: "model", DType: "float16",
		RequiredGPU: "A", RequiredGPUVRAM: 40,
	})
	if parameters.sdOverhead != initial.sdOverhead || parameters.sdRate != initial.sdRate {
		t.Fatalf("expected initial parameters without exact ready record, got %+v", parameters)
	}
	parameters = mustPricingParameters(t, &models.InferenceTask{
		TaskType: models.TaskTypeSD, ModelName: "model", DType: "float16",
		RequiredGPU: "C", RequiredGPUVRAM: 40,
	})
	if parameters.sdOverhead != initial.sdOverhead || parameters.sdRate != initial.sdRate {
		t.Fatalf("expected initial parameters for GPU without record, got %+v", parameters)
	}
}

func TestComputeExecutionTimeoutColdStartUsesInitialWhenExactRecordUnready(t *testing.T) {
	initTaskPricingTestStore(t)
	emptyFilesHash := models.RequiredModelFilesHash(nil)
	for _, record := range []models.GPUExecutionCalibration{
		{
			TaskType: models.TaskTypeSD, GPUName: "target", GPUVram: 40,
			RequiredModelFilesHash: emptyFilesHash.Bytes(),
			SDOverheadSeconds:      30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 1.0 / (512 * 512), SDSuccessSamples: 2,
		},
		{
			TaskType: models.TaskTypeSD, GPUName: "slow", GPUVram: 40,
			RequiredModelFilesHash: emptyFilesHash.Bytes(),
			SDOverheadSeconds:      30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 100.0 / (512 * 512), SDSuccessSamples: 10,
		},
	} {
		storeTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record})
	}
	units := uint64(512 * 512)
	task := &models.InferenceTask{TaskType: models.TaskTypeSD, SDUnits: &units}
	initialPrediction, err := computeEstimatedNodeSeconds(task, initialExecutionParameters(), false)
	if err != nil {
		t.Fatalf("compute initial prediction: %v", err)
	}
	execution := config.GetConfig().Task.Timeout.Execution
	expectedTimeout := uint64(math.Ceil(math.Min(
		math.Max(initialPrediction*execution.TimeoutMultiplier, float64(execution.SD.MinExecutionTimeoutSeconds)),
		float64(execution.SD.MaxExecutionTimeoutSeconds),
	)))
	timeout, err := ComputeExecutionTimeout(task, "target", 40)
	if err != nil {
		t.Fatalf("compute timeout: %v", err)
	}
	if timeout != expectedTimeout {
		t.Fatalf("expected initial cold-start timeout %d, got %d", expectedTimeout, timeout)
	}

	description, err := DescribeExecutionTimeout(task, "target", 40)
	if err != nil {
		t.Fatalf("describe timeout: %v", err)
	}
	if !description.ColdStart {
		t.Fatal("expected cold-start description")
	}
	if description.ComputedTimeout != expectedTimeout {
		t.Fatalf("expected described timeout %d, got %d", expectedTimeout, description.ComputedTimeout)
	}
	if description.PredictedExecutionSeconds != initialPrediction {
		t.Fatalf("expected initial prediction %f, got %f", initialPrediction, description.PredictedExecutionSeconds)
	}
	if description.SelectedDType != "" || description.MinVRAMRequirement != 0 || description.MaxVRAMRequirement != 0 {
		t.Fatalf("cold start must not report a selected record, got %+v", description)
	}
	if description.PredictedExecutionSeconds <= 0 {
		t.Fatalf("expected positive predicted seconds, got %v", description.PredictedExecutionSeconds)
	}
	if description.TimeoutMultiplier <= 0 || description.MinExecutionTimeoutSeconds == 0 || description.MaxExecutionTimeoutSeconds == 0 {
		t.Fatalf("expected timeout clamp inputs, got %+v", description)
	}
}

func TestComputeExecutionTimeoutUsesReadyCalibrationBelowInitialPrediction(t *testing.T) {
	initTaskPricingTestStore(t)
	units := uint64(512 * 512)
	rate := 1.0 / float64(units)
	record := models.GPUExecutionCalibration{
		TaskType: models.TaskTypeSD, GPUName: "target", GPUVram: 40,
		RequiredModelFilesHash: models.RequiredModelFilesHash(nil).Bytes(),
		SDOverheadSeconds:      30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: rate, SDSuccessSamples: 10,
	}
	storeTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record})

	task := &models.InferenceTask{TaskType: models.TaskTypeSD, SDUnits: &units}
	description, err := DescribeExecutionTimeout(task, "target", 40)
	if err != nil {
		t.Fatalf("describe timeout: %v", err)
	}
	expected := config.GetConfig().Task.Pricing.Calibration.InitialSDOverheadSeconds + 1
	if math.Abs(description.PredictedExecutionSeconds-expected) > 1e-9 {
		t.Fatalf("predicted seconds = %f, want ready calibration %f", description.PredictedExecutionSeconds, expected)
	}
	if description.ColdStart {
		t.Fatal("ready exact calibration must not be reported as cold start")
	}
}

func TestComputeExecutionTimeoutIncludesModelSwitch(t *testing.T) {
	initTaskPricingTestStore(t)
	textBytes, maxTokens, imageCount, imagePixels := uint64(100), uint64(10), uint64(0), uint64(0)
	task := &models.InferenceTask{
		TaskType: models.TaskTypeLLM, LLMTextInputBytes: &textBytes, LLMMaxNewTokens: &maxTokens,
		LLMImageCount: &imageCount, LLMImagePixels: &imagePixels,
	}
	withoutSwitch, err := ComputeExecutionTimeout(task, "A100", 40, false)
	if err != nil {
		t.Fatalf("compute timeout without switch: %v", err)
	}
	withSwitch, err := ComputeExecutionTimeout(task, "A100", 40, true)
	if err != nil {
		t.Fatalf("compute timeout with switch: %v", err)
	}
	expectedIncrease := uint64(math.Ceil(config.GetConfig().Task.Pricing.Calibration.InitialLLMModelSwitchSeconds *
		config.GetConfig().Task.Timeout.Execution.TimeoutMultiplier))
	if withSwitch-withoutSwitch != expectedIncrease {
		t.Fatalf("model switch timeout increase = %d, want %d", withSwitch-withoutSwitch, expectedIncrease)
	}
}

func TestLLMEWLSSingleLargeInputSampleFits(t *testing.T) {
	for _, inputBytes := range []uint64{12_221, 18_271} {
		t.Run(fmt.Sprintf("%d_bytes", inputBytes), func(t *testing.T) {
			initTaskPricingTestStore(t)
			record := calibrateTestLLMSample(t, fmt.Sprintf("large-input-%d", inputBytes), inputBytes, 128, 60)

			if record.LLMSuccessSamples != 1 {
				t.Fatalf("LLMSuccessSamples = %d, want 1", record.LLMSuccessSamples)
			}
			for i, coefficient := range parametersFromRecord(&record).llm.values() {
				if coefficient < 0 || math.IsNaN(coefficient) || math.IsInf(coefficient, 0) {
					t.Fatalf("coefficient %d is not finite and non-negative: %v", i, coefficient)
				}
			}
			initial := initialExecutionParameters().llm
			if math.Abs(record.LLMModelSwitchSeconds-initial.modelSwitchSeconds) > 1e-9 ||
				math.Abs(record.LLMSecondsPerImage-initial.secondsPerImage) > 1e-9 ||
				math.Abs(record.LLMSecondsPerMegapixel-initial.secondsPerMegapixel) > 1e-9 {
				t.Fatalf("unobserved coefficients did not retain their initial values: %+v", record)
			}
		})
	}
}

func TestLLMEWLSStoresSmallInputInOriginalByteUnits(t *testing.T) {
	initTaskPricingTestStore(t)
	record := calibrateTestLLMSample(t, "small-input", 10, 20, 20)
	alpha := config.GetConfig().Task.Pricing.Calibration.CalibrationAlpha

	if record.LLMXTX01 != alpha*10 || record.LLMXTX11 != alpha*10*10 {
		t.Fatalf("input-byte matrix entries were scaled before persistence: XTX01=%v XTX11=%v", record.LLMXTX01, record.LLMXTX11)
	}
	if record.LLMXTY1 != alpha*10*20 {
		t.Fatalf("input-byte XTy entry = %v, want %v", record.LLMXTY1, alpha*10*20)
	}
}

func TestLLMEWLSFitsIndependentNonnegativeCoefficients(t *testing.T) {
	initTaskPricingTestStore(t)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	samples := []struct {
		input, output uint64
		seconds       float64
	}{
		{100, 10, 20},
		{200, 40, 40},
		{400, 20, 40},
	}
	for i, sample := range samples {
		taskID := fmt.Sprintf("llm-%d", i)
		task := &models.InferenceTask{
			TaskIDCommitment: taskID,
			TaskType:         models.TaskTypeLLM,
			Status:           models.TaskEndSuccess,
			LLMInputBytes:    &sample.input,
			StartTime:        sql.NullTime{Time: start, Valid: true},
			ScoreReadyTime:   sql.NullTime{Time: start.Add(time.Duration(sample.seconds * float64(time.Second))), Valid: true},
		}
		setTestLLMWorkload(task, &sample.input)
		CaptureTaskExecutionGPUSnapshot(taskID, "A100", 40)
		if err := CalibrateUploadedLLMTask(task, sample.output); err != nil {
			t.Fatalf("calibrate sample %d: %v", i, err)
		}
	}
	var record models.GPUExecutionCalibration
	for _, cached := range testCalibrations() {
		if cached.record.TaskType == models.TaskTypeLLM && cached.record.GPUName == "A100" && cached.record.GPUVram == 40 {
			record = cached.record
		}
	}
	coefficients := []float64{record.LLMConstantSeconds, record.LLMSecondsPerInputByte, record.LLMSecondsPerOutputToken}
	for i, coefficient := range coefficients {
		if coefficient < 0 {
			t.Fatalf("coefficient %d is negative: %f", i, coefficient)
		}
	}
	if math.Abs(record.LLMModelSwitchSeconds-config.GetConfig().Task.Pricing.Calibration.InitialLLMModelSwitchSeconds) > 1e-9 ||
		math.Abs(record.LLMSecondsPerImage-config.GetConfig().Task.Pricing.Calibration.InitialLLMSecondsPerImage) > 1e-9 ||
		math.Abs(record.LLMSecondsPerMegapixel-config.GetConfig().Task.Pricing.Calibration.InitialLLMSecondsPerMegapixel) > 1e-9 {
		t.Fatalf("unobserved coefficients did not retain their initial values: %+v", record)
	}
}

func TestCalibrateUploadedLLMTaskDoesNotCommitWhenFitFails(t *testing.T) {
	initTaskPricingTestStore(t)
	cfg := config.GetConfig()
	originalRegularization := cfg.Task.Pricing.Calibration.CalibrationRegularization
	cfg.Task.Pricing.Calibration.CalibrationRegularization = 0
	t.Cleanup(func() {
		cfg.Task.Pricing.Calibration.CalibrationRegularization = originalRegularization
	})

	key := gpuCalibrationKey{taskType: models.TaskTypeLLM, name: "A100", vram: 40, dtype: "bfloat16", requiredModelFilesHash: models.RequiredModelFilesHash(nil)}
	storeTestCalibration(key, &cachedGPUCalibration{record: models.GPUExecutionCalibration{
		TaskType:                 models.TaskTypeLLM,
		GPUName:                  "A100",
		GPUVram:                  40,
		DType:                    "bfloat16",
		LLMConstantSeconds:       30,
		LLMSecondsPerInputByte:   0.0001,
		LLMSecondsPerOutputToken: 0.1,
		LLMSuccessSamples:        4,
	}})

	input := uint64(100)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	task := &models.InferenceTask{
		TaskIDCommitment: "llm-fit-fail",
		TaskType:         models.TaskTypeLLM,
		Status:           models.TaskEndSuccess,
		LLMInputBytes:    &input,
		StartTime:        sql.NullTime{Time: start, Valid: true},
		ScoreReadyTime:   sql.NullTime{Time: start.Add(20 * time.Second), Valid: true},
	}
	setTestLLMWorkload(task, &input)
	CaptureTaskExecutionGPUSnapshot(task.TaskIDCommitment, "A100", 40)
	if err := CalibrateUploadedLLMTask(task, 10); err == nil {
		t.Fatal("expected fit failure")
	} else if !strings.Contains(err.Error(), "does not produce a positive finite scale") {
		t.Fatalf("unexpected fit failure: %v", err)
	}

	cached := testCalibration(t, key)
	record := cached.record
	dirty := cached.dirtyVersion != 0
	if record.LLMSuccessSamples != 4 {
		t.Fatalf("LLMSuccessSamples = %d, want 4", record.LLMSuccessSamples)
	}
	if record.LLMConstantSeconds != 30 || record.LLMSecondsPerInputByte != 0.0001 || record.LLMSecondsPerOutputToken != 0.1 {
		t.Fatalf("coefficients changed after failed fit: %+v", record)
	}
	if record.LLMXTX00 != 0 || record.LLMXTX11 != 0 || record.LLMXTX22 != 0 ||
		record.LLMXTY0 != 0 || record.LLMXTY1 != 0 || record.LLMXTY2 != 0 {
		t.Fatalf("matrix changed after failed fit: %+v", record)
	}
	if dirty {
		t.Fatal("failed fit marked record dirty")
	}
}

func TestDeleteGroupRefundExecutionGPUSnapshots(t *testing.T) {
	initTaskPricingTestStore(t)
	ctx := context.Background()
	db := config.GetDB()
	if err := db.AutoMigrate(&models.InferenceTask{}); err != nil {
		t.Fatalf("migrate inference tasks: %v", err)
	}

	const taskID = "cleanup-group"
	validated := &models.InferenceTask{
		TaskIDCommitment: "cleanup-validated",
		TaskID:           taskID,
		Status:           models.TaskGroupValidated,
		TaskType:         models.TaskTypeLLM,
	}
	refund := &models.InferenceTask{
		TaskIDCommitment: "cleanup-refund",
		TaskID:           taskID,
		Status:           models.TaskEndGroupRefund,
		TaskType:         models.TaskTypeLLM,
	}
	other := &models.InferenceTask{
		TaskIDCommitment: "cleanup-other",
		TaskID:           taskID,
		Status:           models.TaskEndAborted,
		TaskType:         models.TaskTypeLLM,
	}
	for _, task := range []*models.InferenceTask{validated, refund, other} {
		if err := db.Create(task).Error; err != nil {
			t.Fatalf("create task %s: %v", task.TaskIDCommitment, err)
		}
		CaptureTaskExecutionGPUSnapshot(task.TaskIDCommitment, "A100", 40)
	}

	DeleteGroupRefundExecutionGPUSnapshots(ctx, db, taskID)

	if _, _, ok := TaskExecutionGPUSnapshot(refund.TaskIDCommitment); ok {
		t.Fatal("expected EndGroupRefund snapshot deleted")
	}
	if _, _, ok := TaskExecutionGPUSnapshot(validated.TaskIDCommitment); !ok {
		t.Fatal("expected GroupValidated snapshot retained by this helper")
	}
	if _, _, ok := TaskExecutionGPUSnapshot(other.TaskIDCommitment); !ok {
		t.Fatal("expected non-refund snapshot retained by this helper")
	}
}

func TestCalibrationFlushPersistsDirtyRecord(t *testing.T) {
	initTaskPricingTestStore(t)
	start := time.Now()
	units := uint64(512 * 512)
	task := &models.InferenceTask{
		TaskIDCommitment: "flush-task",
		TaskType:         models.TaskTypeSD,
		Status:           models.TaskValidated,
		SDUnits:          &units,
		StartTime:        sql.NullTime{Time: start, Valid: true},
		ScoreReadyTime:   sql.NullTime{Time: start.Add(60 * time.Second), Valid: true},
	}
	CaptureTaskExecutionGPUSnapshot(task.TaskIDCommitment, "A100", 40)
	if err := CalibrateValidatedSDTask(task); err != nil {
		t.Fatalf("calibrate: %v", err)
	}
	if err := FlushTaskPricingCalibration(context.Background(), config.GetDB()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	records, err := models.LoadGPUExecutionCalibrations(context.Background(), config.GetDB())
	if err != nil {
		t.Fatalf("load records: %v", err)
	}
	if len(records) != 1 || records[0].SDSuccessSamples != 1 {
		t.Fatalf("unexpected persisted records: %+v", records)
	}
}

func TestCalibrationFlushRetainsConcurrentUpdate(t *testing.T) {
	initTaskPricingTestStore(t)
	start := time.Now()
	units := uint64(512 * 512)
	task := &models.InferenceTask{
		TaskIDCommitment: "concurrent-flush", TaskType: models.TaskTypeSD, Status: models.TaskValidated,
		ModelName: "model", DType: "float16", MinVRAM: 8, SDUnits: &units,
		TaskArgs:       `{"base_model":"model","dtype":"float16","task_config":{"num_images_per_prompt":1,"image_width":512,"image_height":512,"steps":1}}`,
		StartTime:      sql.NullTime{Time: start, Valid: true},
		ScoreReadyTime: sql.NullTime{Time: start.Add(60 * time.Second), Valid: true},
	}
	CaptureTaskExecutionGPUSnapshot(task.TaskIDCommitment, "A100", 40)
	if err := CalibrateValidatedSDTask(task); err != nil {
		t.Fatalf("initial calibration: %v", err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	const callback = "test:block_calibration_flush"
	db := config.GetDB()
	if err := db.Callback().Create().Before("gorm:create").Register(callback, func(*gorm.DB) {
		close(entered)
		<-release
	}); err != nil {
		t.Fatalf("register callback: %v", err)
	}
	t.Cleanup(func() { _ = db.Callback().Create().Remove(callback) })
	done := make(chan error, 1)
	go func() {
		done <- FlushTaskPricingCalibration(context.Background(), db)
	}()
	<-entered
	task.ScoreReadyTime.Time = start.Add(90 * time.Second)
	if err := CalibrateValidatedSDTask(task); err != nil {
		t.Fatalf("concurrent calibration: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("flush: %v", err)
	}
	key, err := taskCalibrationKey(task, "A100", 40)
	if err != nil {
		t.Fatalf("calibration key: %v", err)
	}
	dirty := testCalibration(t, key).dirtyVersion
	if dirty == 0 {
		t.Fatal("concurrent update was incorrectly marked clean")
	}
}

func TestInitTaskPricingResetsOldLLMFormulaAndPreservesSD(t *testing.T) {
	initServiceTestConfig(t)
	db := config.GetDB()
	if err := db.AutoMigrate(&models.GPUExecutionCalibration{}); err != nil {
		t.Fatalf("migrate calibrations: %v", err)
	}
	record := models.GPUExecutionCalibration{
		GPUName: "A100", GPUVram: 40, SDOverheadSeconds: 30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.25, SDSuccessSamples: 7,
		LLMConstantSeconds: 1, LLMSecondsPerInputByte: 2, LLMSecondsPerOutputToken: 3,
		LLMFormulaVersion: 1, LLMSuccessSamples: 9, LLMXTX00: 1, LLMXTY0: 1,
		RequiredModelFilesHash: make([]byte, 32), QuantizationConfigHash: make([]byte, 32),
	}
	if err := db.Create(&record).Error; err != nil {
		t.Fatalf("seed old calibration: %v", err)
	}
	if err := InitTaskPricing(context.Background(), db); err != nil {
		t.Fatalf("init task pricing: %v", err)
	}
	cached := testCalibration(t, gpuCalibrationKey{name: "A100", vram: 40})
	if cached.record.SDOverheadSeconds != 30 || cached.record.SecondsPerSDPixelStep != 0.25 || cached.record.SDSuccessSamples != 7 {
		t.Fatalf("SD calibration changed: %+v", cached.record)
	}
	if cached.record.LLMFormulaVersion != llmFormulaVersion || cached.record.LLMSuccessSamples != 0 ||
		cached.record.LLMConstantSeconds != config.GetConfig().Task.Pricing.Calibration.InitialLLMConstantSeconds ||
		cached.dirtyVersion == 0 {
		t.Fatalf("old LLM formula was not reset: %+v", cached)
	}
}

func TestInitTaskPricingResetsOldSDFormulaAndPreservesLLM(t *testing.T) {
	initServiceTestConfig(t)
	db := config.GetDB()
	if err := db.AutoMigrate(&models.GPUExecutionCalibration{}); err != nil {
		t.Fatalf("migrate calibrations: %v", err)
	}
	record := models.GPUExecutionCalibration{
		GPUName: "A100", GPUVram: 40, SecondsPerSDPixelStep: 0.25, SDSuccessSamples: 7,
		LLMConstantSeconds: 12, LLMSecondsPerInputByte: 0.002, LLMSecondsPerOutputToken: 0.2,
		LLMFormulaVersion: llmFormulaVersion, LLMSuccessSamples: 9, LLMXTX00: 1, LLMXTY0: 1,
		RequiredModelFilesHash: make([]byte, 32), QuantizationConfigHash: make([]byte, 32),
	}
	if err := db.Create(&record).Error; err != nil {
		t.Fatalf("seed old calibration: %v", err)
	}
	if err := InitTaskPricing(context.Background(), db); err != nil {
		t.Fatalf("init task pricing: %v", err)
	}
	cached := testCalibration(t, gpuCalibrationKey{name: "A100", vram: 40})
	initial := initialExecutionParameters()
	if cached.record.SDFormulaVersion != sdFormulaVersion || cached.record.SDSuccessSamples != 0 ||
		cached.record.SDOverheadSeconds != initial.sdOverhead ||
		cached.record.SecondsPerSDPixelStep != initial.sdRate ||
		cached.dirtyVersion == 0 {
		t.Fatalf("old SD formula was not reset: %+v", cached)
	}
	if cached.record.LLMSuccessSamples != 9 || cached.record.LLMConstantSeconds != 12 || cached.record.LLMXTX00 != 1 {
		t.Fatalf("LLM calibration changed: %+v", cached.record)
	}
}

func TestTaskPricingAggregationAveragesSDOverhead(t *testing.T) {
	initTaskPricingTestStore(t)
	emptyFilesHash := models.RequiredModelFilesHash(nil)
	for _, record := range []models.GPUExecutionCalibration{
		{
			TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 40, ModelName: "model", DType: "float16",
			RequiredModelFilesHash: emptyFilesHash.Bytes(),
			SDOverheadSeconds:      10, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 10.0 / (512 * 512), SDSuccessSamples: 10,
		},
		{
			TaskType: models.TaskTypeSD, GPUName: "B", GPUVram: 80, ModelName: "model", DType: "float16",
			RequiredModelFilesHash: emptyFilesHash.Bytes(),
			SDOverheadSeconds:      50, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 10.0 / (512 * 512), SDSuccessSamples: 10,
		},
	} {
		storeTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record})
	}
	task := &models.InferenceTask{
		TaskType: models.TaskTypeSD,
		TaskArgs: testSDPricingTaskArgs,
		MinVRAM:  32,
	}
	if err := ApplyTaskPricing(task); err != nil {
		t.Fatalf("apply task pricing: %v", err)
	}
	if math.Abs(task.EstimatedNodeSeconds-40) > 1e-9 {
		t.Fatalf("expected averaged overhead estimate 40, got %f", task.EstimatedNodeSeconds)
	}
}

func TestCalibrateValidatedSDTaskTruncatesPositiveResidual(t *testing.T) {
	initTaskPricingTestStore(t)
	units := uint64(512 * 512)
	calibrateTestSDSample(t, "sd-outlier", units, 10_000, "A100", 40)
	overhead, secondsPer512 := testSDCoefficients("A100", 40)
	predicted := overhead + secondsPer512
	if predicted > 200 {
		t.Fatalf("expected truncated residual, got prediction %f", predicted)
	}
}

func TestCalibrateValidatedSDTaskDoesNotCommitWhenFitFails(t *testing.T) {
	initTaskPricingTestStore(t)
	cfg := config.GetConfig()
	originalRegularization := cfg.Task.Pricing.Calibration.CalibrationRegularization
	cfg.Task.Pricing.Calibration.CalibrationRegularization = 0
	t.Cleanup(func() {
		cfg.Task.Pricing.Calibration.CalibrationRegularization = originalRegularization
	})

	key := gpuCalibrationKey{taskType: models.TaskTypeSD, name: "A100", vram: 40, dtype: "bfloat16", requiredModelFilesHash: models.RequiredModelFilesHash(nil)}
	storeTestCalibration(key, &cachedGPUCalibration{record: models.GPUExecutionCalibration{
		TaskType:              models.TaskTypeSD,
		GPUName:               "A100",
		GPUVram:               40,
		DType:                 "bfloat16",
		SDOverheadSeconds:     30,
		SecondsPerSDPixelStep: 0.00003814697265625,
		SDFormulaVersion:      sdFormulaVersion,
		SDXTX00:               -1,
		SDSuccessSamples:      4,
	}})

	units := uint64(512 * 512)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	task := &models.InferenceTask{
		TaskIDCommitment: "sd-fit-fail",
		TaskType:         models.TaskTypeSD,
		Status:           models.TaskValidated,
		DType:            "bfloat16",
		TaskArgs:         `{"base_model":"model","dtype":"bfloat16","task_config":{"num_images_per_prompt":1,"image_width":512,"image_height":512,"steps":1}}`,
		SDUnits:          &units,
		StartTime:        sql.NullTime{Time: start, Valid: true},
		ScoreReadyTime:   sql.NullTime{Time: start.Add(20 * time.Second), Valid: true},
	}
	CaptureTaskExecutionGPUSnapshot(task.TaskIDCommitment, "A100", 40)
	if err := CalibrateValidatedSDTask(task); err == nil {
		t.Fatal("expected fit failure")
	} else if !strings.Contains(err.Error(), "does not produce a positive finite scale") {
		t.Fatalf("unexpected fit failure: %v", err)
	}

	cached := testCalibration(t, key)
	record := cached.record
	dirty := cached.dirtyVersion != 0
	if record.SDSuccessSamples != 4 {
		t.Fatalf("SDSuccessSamples = %d, want 4", record.SDSuccessSamples)
	}
	if record.SDOverheadSeconds != 30 || record.SDXTX00 != -1 || record.SDXTY0 != 0 {
		t.Fatalf("coefficients changed after failed fit: %+v", record)
	}
	if dirty {
		t.Fatal("failed fit marked record dirty")
	}
}

func TestCleanupTaskExecutionGPUSnapshotsExcludesQueueTimeout(t *testing.T) {
	initTaskPricingTestStore(t)
	timeouts := config.GetConfig().Task.Timeout
	maxAgeWithoutQueue := time.Duration(maxExecutionTimeoutSeconds()+
		timeouts.AppValidationTimeoutSeconds+timeouts.ResultUploadTimeoutSeconds) * time.Second
	now := time.Now()

	CaptureTaskExecutionGPUSnapshot("fresh-snapshot", "A100", 40)
	storeTestSnapshot("stale-after-start", executionGPUSnapshot{
		GPUName: "A100", GPUVram: 40, CapturedAt: now.Add(-(maxAgeWithoutQueue + time.Second)),
	})
	storeTestSnapshot("still-within-queue-window", executionGPUSnapshot{
		GPUName: "A100", GPUVram: 40,
		CapturedAt: now.Add(-(maxAgeWithoutQueue - time.Minute)),
	})

	removed := CleanupTaskExecutionGPUSnapshots(now)
	if removed != 1 {
		t.Fatalf("expected one stale snapshot removed, got %d", removed)
	}
	if _, _, ok := TaskExecutionGPUSnapshot("stale-after-start"); ok {
		t.Fatal("snapshot older than post-start lifecycle must be removed")
	}
	if _, _, ok := TaskExecutionGPUSnapshot("still-within-queue-window"); !ok {
		t.Fatal("snapshot still inside post-start lifecycle must be retained")
	}
	if _, _, ok := TaskExecutionGPUSnapshot("fresh-snapshot"); !ok {
		t.Fatal("fresh snapshot must be retained")
	}
}

func TestCalibrateUploadedLLMTaskSkipsResidualTruncateWhenPredictionNonPositive(t *testing.T) {
	initTaskPricingTestStore(t)
	key := gpuCalibrationKey{taskType: models.TaskTypeLLM, name: "A100", vram: 40, dtype: "bfloat16", requiredModelFilesHash: models.RequiredModelFilesHash(nil)}
	storeTestCalibration(key, &cachedGPUCalibration{record: models.GPUExecutionCalibration{
		TaskType: models.TaskTypeLLM, GPUName: "A100", GPUVram: 40, DType: "bfloat16",
	}})

	input := uint64(1000)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	task := &models.InferenceTask{
		TaskIDCommitment: "llm-zero-prediction",
		TaskType:         models.TaskTypeLLM,
		Status:           models.TaskEndSuccess,
		DType:            "bfloat16",
		TaskArgs:         testLLMPricingTaskArgs,
		LLMInputBytes:    &input,
		StartTime:        sql.NullTime{Time: start, Valid: true},
		ScoreReadyTime:   sql.NullTime{Time: start.Add(120 * time.Second), Valid: true},
	}
	setTestLLMWorkload(task, &input)
	CaptureTaskExecutionGPUSnapshot(task.TaskIDCommitment, "A100", 40)
	if err := CalibrateUploadedLLMTask(task, 50); err != nil {
		t.Fatalf("calibrate: %v", err)
	}

	record := testCalibration(t, key).record
	if record.LLMSuccessSamples != 1 {
		t.Fatalf("expected one success sample, got %d", record.LLMSuccessSamples)
	}
	if record.LLMXTY0 <= 0 {
		t.Fatalf("expected non-truncated actual to update XTy, got xty0=%f", record.LLMXTY0)
	}
	if record.LLMConstantSeconds <= 0 && record.LLMSecondsPerInputByte <= 0 && record.LLMSecondsPerOutputToken <= 0 {
		t.Fatalf("expected at least one positive fitted coefficient, got %+v", record)
	}
}

func TestCalibrationSeparatesModelConfigAndUpdatesVRAMRange(t *testing.T) {
	initTaskPricingTestStore(t)
	start := time.Now()
	units := uint64(512 * 512)
	calibrate := func(id, model, dtype string, quantizationID byte, minVRAM uint64) {
		task := &models.InferenceTask{
			TaskIDCommitment: id, TaskType: models.TaskTypeSD, Status: models.TaskValidated,
			ModelName: model, DType: dtype, MinVRAM: minVRAM, SDUnits: &units,
			TaskArgs:               fmt.Sprintf(`{"base_model":%q,"dtype":%q,"task_config":{"num_images_per_prompt":1,"image_width":512,"image_height":512,"steps":1}}`, model, dtype),
			QuantizationConfigHash: models.Hash32{quantizationID}.Bytes(),
			StartTime:              sql.NullTime{Time: start, Valid: true},
			ScoreReadyTime:         sql.NullTime{Time: start.Add(60 * time.Second), Valid: true},
		}
		CaptureTaskExecutionGPUSnapshot(id, "A100", 40)
		if err := CalibrateValidatedSDTask(task); err != nil {
			t.Fatalf("calibrate %s: %v", id, err)
		}
	}
	calibrate("a-8", "model-a", "float16", 0, 8)
	calibrate("a-16", "model-a", "float16", 0, 16)
	calibrate("b-12", "model-b", "bfloat16", 0, 12)
	calibrate("quantized", "model-a", "float16", 4, 12)

	if records := testCalibrations(); len(records) != 3 {
		t.Fatalf("records = %d, want 3", len(records))
	}
	key := gpuCalibrationKey{
		taskType: models.TaskTypeSD, name: "A100", vram: 40, modelName: "model-a",
		dtype: "float16", requiredModelFilesHash: models.RequiredModelFilesHash(nil),
	}
	record := testCalibration(t, key).record
	if record.MinVRAMRequirement != 8 || record.MaxVRAMRequirement != 16 || record.SDSuccessSamples != 2 {
		t.Fatalf("unexpected model-a range: %+v", record)
	}
}

func TestPricingUsesExactDTypeCalibration(t *testing.T) {
	initTaskPricingTestStore(t)
	emptyFilesHash := models.RequiredModelFilesHash(nil)
	for _, item := range []struct {
		dtype string
		rate  float64
	}{{"float16", 10}, {"bfloat16", 30}} {
		record := models.GPUExecutionCalibration{
			TaskType: models.TaskTypeSD, GPUName: "A100", GPUVram: 40, ModelName: "model",
			DType:                  item.dtype,
			RequiredModelFilesHash: emptyFilesHash.Bytes(),
			MinVRAMRequirement:     8, MaxVRAMRequirement: 24,
			SDOverheadSeconds: 30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: item.rate / (512 * 512), SDSuccessSamples: 10,
		}
		storeTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record})
	}
	task := &models.InferenceTask{
		TaskType: models.TaskTypeSD,
		TaskArgs: `{"base_model":"model","dtype":"bfloat16","task_config":{"num_images_per_prompt":1,"image_width":512,"image_height":512,"steps":1}}`,
		MinVRAM:  16,
	}
	if err := ApplyTaskPricing(task); err != nil {
		t.Fatalf("apply pricing: %v", err)
	}
	if math.Abs(task.EstimatedNodeSeconds-60) > 1e-9 {
		t.Fatalf("estimated seconds = %v, want 60", task.EstimatedNodeSeconds)
	}
}

func TestUnknownModelPricingIgnoresOtherModelCalibration(t *testing.T) {
	initTaskPricingTestStore(t)
	emptyFilesHash := models.RequiredModelFilesHash(nil)
	for _, record := range []models.GPUExecutionCalibration{
		{TaskType: models.TaskTypeSD, GPUName: "A100", GPUVram: 40, ModelName: "small", DType: "float16", RequiredModelFilesHash: emptyFilesHash.Bytes(), MinVRAMRequirement: 8, MaxVRAMRequirement: 12, SDOverheadSeconds: 30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 100.0 / (512 * 512), SDSuccessSamples: 10},
		{TaskType: models.TaskTypeSD, GPUName: "A100", GPUVram: 40, ModelName: "large", DType: "float16", RequiredModelFilesHash: emptyFilesHash.Bytes(), MinVRAMRequirement: 20, MaxVRAMRequirement: 24, SDOverheadSeconds: 30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 20.0 / (512 * 512), SDSuccessSamples: 10},
	} {
		storeTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record})
	}
	task := &models.InferenceTask{TaskType: models.TaskTypeSD, TaskArgs: `{"base_model":"unknown","dtype":"float16","task_config":{"num_images_per_prompt":1,"image_width":512,"image_height":512,"steps":1}}`, MinVRAM: 18}
	if err := ApplyTaskPricing(task); err != nil {
		t.Fatalf("apply pricing: %v", err)
	}
	cfg := config.GetConfig().Task.Pricing.Calibration
	initialEstimate := cfg.InitialSDOverheadSeconds + cfg.InitialSecondsPerSDPixelStep*512*512
	if math.Abs(task.EstimatedNodeSeconds-initialEstimate) > 1e-9 {
		t.Fatalf("estimated seconds = %v, want initial %v", task.EstimatedNodeSeconds, initialEstimate)
	}
}

func TestPricingAndTimeoutIsolateModelRevisions(t *testing.T) {
	initTaskPricingTestStore(t)
	revA := models.Hash32{0xaa}
	revB := models.Hash32{0xbb}
	revAFilesHash := models.RequiredModelFilesHash([]models.Hash32{revA})
	revBFilesHash := models.RequiredModelFilesHash([]models.Hash32{revB})

	for _, item := range []struct {
		filesHash models.Hash32
		rate      float64
	}{
		{revAFilesHash, 10},
		{revBFilesHash, 90},
	} {
		record := models.GPUExecutionCalibration{
			TaskType:               models.TaskTypeSD,
			GPUName:                "A100",
			GPUVram:                40,
			ModelName:              "model",
			DType:                  "float16",
			RequiredModelFilesHash: item.filesHash.Bytes(),
			SDOverheadSeconds:      30,
			SDFormulaVersion:       sdFormulaVersion,
			SecondsPerSDPixelStep:  item.rate / (512 * 512),
			SDSuccessSamples:       10,
		}
		storeTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record})
	}

	taskA := &models.InferenceTask{
		TaskType:                models.TaskTypeSD,
		TaskArgs:                testSDPricingTaskArgs,
		MinVRAM:                 16,
		RequiredModelFileHashes: models.EncodeHashList([]models.Hash32{revA}),
	}
	if err := ApplyTaskPricing(taskA); err != nil {
		t.Fatalf("apply pricing for rev A: %v", err)
	}
	if math.Abs(taskA.EstimatedNodeSeconds-40) > 1e-9 {
		t.Fatalf("rev A estimated seconds = %v, want 40", taskA.EstimatedNodeSeconds)
	}

	taskB := &models.InferenceTask{
		TaskType:                models.TaskTypeSD,
		TaskArgs:                testSDPricingTaskArgs,
		MinVRAM:                 16,
		RequiredModelFileHashes: models.EncodeHashList([]models.Hash32{revB}),
	}
	if err := ApplyTaskPricing(taskB); err != nil {
		t.Fatalf("apply pricing for rev B: %v", err)
	}
	if math.Abs(taskB.EstimatedNodeSeconds-120) > 1e-9 {
		t.Fatalf("rev B estimated seconds = %v, want 120", taskB.EstimatedNodeSeconds)
	}

	revC := models.Hash32{0xcc}
	taskUnreadyRev := &models.InferenceTask{
		TaskType:                models.TaskTypeSD,
		TaskArgs:                testSDPricingTaskArgs,
		MinVRAM:                 16,
		RequiredModelFileHashes: models.EncodeHashList([]models.Hash32{revC}),
	}
	if err := ApplyTaskPricing(taskUnreadyRev); err != nil {
		t.Fatalf("apply pricing for uncalibrated rev: %v", err)
	}
	cfg := config.GetConfig().Task.Pricing.Calibration
	initialEstimate := cfg.InitialSDOverheadSeconds + cfg.InitialSecondsPerSDPixelStep*512*512
	if math.Abs(taskUnreadyRev.EstimatedNodeSeconds-initialEstimate) > 1e-9 {
		t.Fatalf("uncalibrated rev estimated seconds = %v, want initial %v", taskUnreadyRev.EstimatedNodeSeconds, initialEstimate)
	}

	descriptionB, err := DescribeExecutionTimeout(taskB, "A100", 40)
	if err != nil {
		t.Fatalf("describe timeout for rev B: %v", err)
	}
	if descriptionB.ColdStart || math.Abs(descriptionB.PredictedExecutionSeconds-120) > 1e-9 {
		t.Fatalf("rev B timeout description = %+v, want ready prediction 120", descriptionB)
	}
}

func TestUnknownModelTimeoutIgnoresOtherModelCalibration(t *testing.T) {
	initTaskPricingTestStore(t)
	for _, rate := range []float64{10, 100} {
		record := models.GPUExecutionCalibration{
			TaskType: models.TaskTypeSD, GPUName: "A100", GPUVram: 40,
			ModelName: fmt.Sprintf("model-%v", rate), DType: "float16",
			MinVRAMRequirement: 16, MaxVRAMRequirement: 16,
			SDOverheadSeconds: 30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: rate / (512 * 512), SDSuccessSamples: 10,
		}
		storeTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record})
	}
	units := uint64(512 * 512)
	task := &models.InferenceTask{
		TaskType: models.TaskTypeSD, ModelName: "unknown", DType: "float16",
		TaskArgs: `{"base_model":"unknown","dtype":"float16","task_config":{"num_images_per_prompt":1,"image_width":512,"image_height":512,"steps":1}}`,
		MinVRAM:  16, SDUnits: &units,
	}
	description, err := DescribeExecutionTimeout(task, "A100", 40)
	if err != nil {
		t.Fatalf("describe timeout: %v", err)
	}
	initialPrediction, err := computeEstimatedNodeSeconds(task, initialExecutionParameters(), false)
	if err != nil {
		t.Fatalf("compute initial prediction: %v", err)
	}
	if !description.ColdStart || math.Abs(description.PredictedExecutionSeconds-initialPrediction) > 1e-9 {
		t.Fatalf("unknown model must use initial prediction %f, got %+v", initialPrediction, description)
	}
	minSeconds, maxSeconds, err := ExecutionTimeoutBounds(models.TaskTypeSD)
	if err != nil {
		t.Fatalf("execution timeout bounds: %v", err)
	}
	multiplier := config.GetConfig().Task.Timeout.Execution.TimeoutMultiplier
	expected := math.Ceil(math.Min(math.Max(initialPrediction*multiplier, float64(minSeconds)), float64(maxSeconds)))
	if float64(description.ComputedTimeout) != expected {
		t.Fatalf("computed timeout = %d, want %f", description.ComputedTimeout, expected)
	}
}

func TestExecutionTimeoutClampUsesTaskTypeBounds(t *testing.T) {
	initTaskPricingTestStore(t)
	config.GetConfig().Task.Timeout.Execution.SD = config.ExecutionTimeoutBoundsConfig{
		MinExecutionTimeoutSeconds: 1000,
		MaxExecutionTimeoutSeconds: 1200,
	}
	units := uint64(512 * 512)
	task := &models.InferenceTask{TaskType: models.TaskTypeSD, SDUnits: &units}
	description, err := DescribeExecutionTimeout(task, "A100", 40)
	if err != nil {
		t.Fatalf("describe timeout: %v", err)
	}
	if description.MinExecutionTimeoutSeconds != 1000 || description.MaxExecutionTimeoutSeconds != 1200 {
		t.Fatalf("clamp bounds = %d..%d, want 1000..1200", description.MinExecutionTimeoutSeconds, description.MaxExecutionTimeoutSeconds)
	}
	if description.ComputedTimeout != 1000 {
		t.Fatalf("computed timeout = %d, want SD min 1000", description.ComputedTimeout)
	}
}

func TestExecutionTimeoutBoundsReturnsValuesForEachRelayOwnedType(t *testing.T) {
	initServiceTestConfig(t)
	execution := &config.GetConfig().Task.Timeout.Execution
	execution.SD = config.ExecutionTimeoutBoundsConfig{MinExecutionTimeoutSeconds: 180, MaxExecutionTimeoutSeconds: 1200}
	execution.LLM = config.ExecutionTimeoutBoundsConfig{MinExecutionTimeoutSeconds: 240, MaxExecutionTimeoutSeconds: 2400}
	execution.Video = config.ExecutionTimeoutBoundsConfig{MinExecutionTimeoutSeconds: 600, MaxExecutionTimeoutSeconds: 3600}
	for _, tc := range []struct {
		taskType models.TaskType
		min      uint64
		max      uint64
	}{
		{models.TaskTypeSD, 180, 1200},
		{models.TaskTypeLLM, 240, 2400},
		{models.TaskTypeVideo, 600, 3600},
	} {
		minSeconds, maxSeconds, err := ExecutionTimeoutBounds(tc.taskType)
		if err != nil {
			t.Fatalf("bounds for task type %d: %v", tc.taskType, err)
		}
		if minSeconds != tc.min || maxSeconds != tc.max {
			t.Fatalf("bounds for task type %d = %d..%d, want %d..%d", tc.taskType, minSeconds, maxSeconds, tc.min, tc.max)
		}
	}
	if _, _, err := ExecutionTimeoutBounds(models.TaskTypeSDFTLora); err == nil {
		t.Fatal("expected SDFT LoRA to have no relay-owned execution timeout bounds")
	}
}

func seedSDTimeoutCalibration(gpuName string, gpuVram uint64, secondsPerPixelStep float64, samples uint64) {
	record := models.GPUExecutionCalibration{
		TaskType:               models.TaskTypeSD,
		GPUName:                gpuName,
		GPUVram:                gpuVram,
		RequiredModelFilesHash: models.RequiredModelFilesHash(nil).Bytes(),
		SDOverheadSeconds:      30,
		SDFormulaVersion:       sdFormulaVersion,
		SecondsPerSDPixelStep:  secondsPerPixelStep,
		SDSuccessSamples:       samples,
	}
	storeTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record})
}

func TestDescribeExecutionTimeoutColdStartUsesInitialWithoutExactReadyRecord(t *testing.T) {
	units := uint64(512 * 512)
	fasterRate := 1.0 / float64(units)

	testCases := []struct {
		name string
		seed func()
	}{
		{
			name: "exact GPU record unready and other GPU unready",
			seed: func() {
				seedSDTimeoutCalibration("target", 40, 50.0/float64(units), 2)
				seedSDTimeoutCalibration("other-unready", 40, 80.0/float64(units), 9)
			},
		},
		{
			name: "no exact GPU record and other GPU with the same VRAM ready",
			seed: func() {
				seedSDTimeoutCalibration("other", 40, fasterRate, 10)
			},
		},
		{
			name: "exact GPU record unready and other GPUs with the same VRAM ready",
			seed: func() {
				seedSDTimeoutCalibration("target", 40, 200.0/float64(units), 2)
				seedSDTimeoutCalibration("other-a", 40, fasterRate, 10)
				seedSDTimeoutCalibration("other-b", 40, 3.0/float64(units), 10)
			},
		},
		{
			name: "exact GPU name ready with a different VRAM",
			seed: func() {
				seedSDTimeoutCalibration("target", 80, fasterRate, 10)
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			initTaskPricingTestStore(t)
			cfg := config.GetConfig().Task.Pricing.Calibration
			initialPrediction := cfg.InitialSDOverheadSeconds + cfg.InitialSecondsPerSDPixelStep*float64(units)
			tc.seed()
			task := &models.InferenceTask{TaskType: models.TaskTypeSD, SDUnits: &units}
			description, err := DescribeExecutionTimeout(task, "target", 40)
			if err != nil {
				t.Fatalf("describe timeout: %v", err)
			}
			if !description.ColdStart {
				t.Fatal("expected cold-start description")
			}
			if math.Abs(description.PredictedExecutionSeconds-initialPrediction) > 1e-6 {
				t.Fatalf("predicted seconds = %f, want initial %f", description.PredictedExecutionSeconds, initialPrediction)
			}
		})
	}
}

func TestDescribeExecutionTimeoutReadyExactGPUIgnoresOtherGPURecords(t *testing.T) {
	initTaskPricingTestStore(t)
	units := uint64(512 * 512)
	seedSDTimeoutCalibration("target", 40, 1.0/float64(units), 10)
	seedSDTimeoutCalibration("slow", 40, 100.0/float64(units), 10)

	task := &models.InferenceTask{TaskType: models.TaskTypeSD, SDUnits: &units}
	description, err := DescribeExecutionTimeout(task, "target", 40)
	if err != nil {
		t.Fatalf("describe timeout: %v", err)
	}
	if description.ColdStart {
		t.Fatal("ready exact GPU must not be reported as cold start")
	}
	if math.Abs(description.PredictedExecutionSeconds-31) > 1e-9 {
		t.Fatalf("predicted seconds = %f, want exact GPU prediction 31", description.PredictedExecutionSeconds)
	}
}

func TestDescribeExecutionTimeoutFittedPredictionUsesTypeMaxClamp(t *testing.T) {
	initTaskPricingTestStore(t)
	execution := &config.GetConfig().Task.Timeout.Execution
	execution.SD = config.ExecutionTimeoutBoundsConfig{MinExecutionTimeoutSeconds: 60, MaxExecutionTimeoutSeconds: 200}
	units := uint64(512 * 512)
	seedSDTimeoutCalibration("target", 40, 100.0/float64(units), 10)

	task := &models.InferenceTask{TaskType: models.TaskTypeSD, SDUnits: &units}
	description, err := DescribeExecutionTimeout(task, "target", 40)
	if err != nil {
		t.Fatalf("describe timeout: %v", err)
	}
	expected := math.Ceil(math.Min(math.Max(130*execution.TimeoutMultiplier, 60), 200))
	if float64(description.ComputedTimeout) != expected {
		t.Fatalf("computed timeout = %d, want clamped %f", description.ComputedTimeout, expected)
	}
}

func TestDescribeExecutionTimeoutAppliesEachTaskTypeBounds(t *testing.T) {
	initTaskPricingTestStore(t)
	execution := &config.GetConfig().Task.Timeout.Execution
	execution.SD = config.ExecutionTimeoutBoundsConfig{MinExecutionTimeoutSeconds: 1000, MaxExecutionTimeoutSeconds: 1200}
	execution.Video = config.ExecutionTimeoutBoundsConfig{MinExecutionTimeoutSeconds: 10, MaxExecutionTimeoutSeconds: 20}
	cfg := config.GetConfig().Task.Pricing.Calibration
	multiplier := execution.TimeoutMultiplier

	sdUnits := uint64(512 * 512)
	sdDescription, err := DescribeExecutionTimeout(&models.InferenceTask{TaskType: models.TaskTypeSD, SDUnits: &sdUnits}, "A100", 40)
	if err != nil {
		t.Fatalf("describe SD timeout: %v", err)
	}
	sdPrediction := cfg.InitialSDOverheadSeconds + cfg.InitialSecondsPerSDPixelStep*float64(sdUnits)
	if expected := math.Ceil(math.Min(math.Max(sdPrediction*multiplier, 1000), 1200)); float64(sdDescription.ComputedTimeout) != expected {
		t.Fatalf("SD computed timeout = %d, want %f", sdDescription.ComputedTimeout, expected)
	}

	videoUnits := uint64(1000000)
	videoDescription, err := DescribeExecutionTimeout(&models.InferenceTask{TaskType: models.TaskTypeVideo, VideoUnits: &videoUnits}, "A100", 40)
	if err != nil {
		t.Fatalf("describe video timeout: %v", err)
	}
	videoPrediction := cfg.InitialVideoOverheadSeconds + cfg.InitialSecondsPerVideoUnit*float64(videoUnits)
	if expected := math.Ceil(math.Min(math.Max(videoPrediction*multiplier, 10), 20)); float64(videoDescription.ComputedTimeout) != expected {
		t.Fatalf("video computed timeout = %d, want %f", videoDescription.ComputedTimeout, expected)
	}
	if videoDescription.MinExecutionTimeoutSeconds != 10 || videoDescription.MaxExecutionTimeoutSeconds != 20 {
		t.Fatalf("video bounds = %d..%d, want 10..20", videoDescription.MinExecutionTimeoutSeconds, videoDescription.MaxExecutionTimeoutSeconds)
	}
}

func TestCleanupTaskExecutionGPUSnapshotsUsesLargestExecutionMax(t *testing.T) {
	initTaskPricingTestStore(t)
	execution := &config.GetConfig().Task.Timeout.Execution
	execution.SD.MaxExecutionTimeoutSeconds = 100
	execution.LLM.MaxExecutionTimeoutSeconds = 5000
	execution.Video.MaxExecutionTimeoutSeconds = 3000
	timeouts := config.GetConfig().Task.Timeout
	window := time.Duration(5000+timeouts.AppValidationTimeoutSeconds+timeouts.ResultUploadTimeoutSeconds) * time.Second
	now := time.Now()

	storeTestSnapshot("stale", executionGPUSnapshot{
		GPUName: "A100", GPUVram: 40, CapturedAt: now.Add(-(window + time.Second)),
	})
	storeTestSnapshot("within-llm-window", executionGPUSnapshot{
		GPUName: "A100", GPUVram: 40, CapturedAt: now.Add(-(window - time.Minute)),
	})

	if removed := CleanupTaskExecutionGPUSnapshots(now); removed != 1 {
		t.Fatalf("expected one stale snapshot removed, got %d", removed)
	}
	if _, _, ok := TaskExecutionGPUSnapshot("within-llm-window"); !ok {
		t.Fatal("snapshot inside the LLM execution max window must be retained")
	}
}

func TestAggregateIncrementalTransitionsUpdateStateAndMetrics(t *testing.T) {
	initTaskPricingTestStore(t)
	initial := initialExecutionParameters()
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	recordA := sdTestRecord("A", 24, model, 20, 0.2, 10)
	recordB := sdTestRecord("B", 24, model, 40, 0.4, 10)
	modelKey := keyFromRecord(recordA).modelKey()
	task := &models.InferenceTask{TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16", MinVRAM: 24}

	commit := func(record models.GPUExecutionCalibration) {
		t.Helper()
		if err := commitTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record}); err != nil {
			t.Fatalf("commit calibration %s: %v", record.GPUName, err)
		}
	}
	expectAggregate := func(name string, overhead, rate float64, readyCount int) {
		t.Helper()
		parameters := mustPricingParameters(t, task)
		requireNear(t, name+" state overhead", parameters.sdOverhead, overhead)
		requireNear(t, name+" state rate", parameters.sdRate, rate)
		labels := aggregateMetricLabels(modelKey, 24)
		requireNear(t, name+" metric overhead", gaugeValue(t, metrics.TaskPricingSDOverheadSeconds.WithLabelValues(labels...)), overhead)
		requireNear(t, name+" metric rate", gaugeValue(t, metrics.TaskPricingSecondsPerSDPixelStep.WithLabelValues(labels...)), rate)
		if ready, _ := testGroupReadySummary(t, modelKey); ready != readyCount {
			t.Fatalf("%s: readyCount = %d, want %d", name, ready, readyCount)
		}
	}

	commit(recordA)
	commit(recordB)
	expectAggregate("both ready", 30, 0.3, 2)

	recordA.SDOverheadSeconds, recordA.SecondsPerSDPixelStep = 60, 0.6
	commit(recordA)
	expectAggregate("ready to ready", 50, 0.5, 2)

	recordA.SDSuccessSamples = 0
	commit(recordA)
	expectAggregate("ready to unready", 40, 0.4, 1)

	recordA.SDSuccessSamples = 10
	recordA.SDOverheadSeconds, recordA.SecondsPerSDPixelStep = 20, 0.2
	commit(recordA)
	expectAggregate("unready to ready", 30, 0.3, 2)

	recordB.SDSuccessSamples = 0
	commit(recordB)
	recordA.SDSuccessSamples = 0
	commit(recordA)
	expectAggregate("last ready record removed", initial.sdOverhead, initial.sdRate, 0)
	if count := testAggregateCount(); count != 1 {
		t.Fatalf("aggregate key must be kept when readyCount is zero, got %d aggregates", count)
	}
	group := lookupGroup(modelKey)
	group.stateMu.RLock()
	zeroTotals := group.aggregates[24].totals
	group.stateMu.RUnlock()
	if zeroTotals != (executionParameters{}) {
		t.Fatalf("totals must be reset when readyCount is zero, got %+v", zeroTotals)
	}

	recordB.SDSuccessSamples = 10
	commit(recordB)
	expectAggregate("ready again from zero", 40, 0.4, 1)
}

func TestCommitAffectsOnlyAggregatesWithinGPUVram(t *testing.T) {
	initTaskPricingTestStore(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	recordA := sdTestRecord("A", 16, model, 10, 0.1, 10)
	recordB := sdTestRecord("B", 40, model, 40, 0.4, 10)
	for _, record := range []models.GPUExecutionCalibration{recordA, recordB} {
		if err := commitTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record}); err != nil {
			t.Fatalf("commit calibration: %v", err)
		}
	}
	modelKey := keyFromRecord(recordA).modelKey()
	mustPricingParameters(t, &models.InferenceTask{TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16", MinVRAM: 16})
	mustPricingParameters(t, &models.InferenceTask{TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16", MinVRAM: 40})

	recordC := sdTestRecord("C", 24, model, 100, 1.0, 10)
	group := lookupGroup(modelKey)
	group.stateMu.Lock()
	affected, err := group.commitLocked(keyFromRecord(recordC).hardwareKey(), &cachedGPUCalibration{record: recordC})
	group.stateMu.Unlock()
	if err != nil {
		t.Fatalf("commit calibration: %v", err)
	}
	if len(affected) != 1 || affected[0] != 16 {
		t.Fatalf("affected aggregates = %v, want [16]", affected)
	}

	requireNear(t, "min_vram 16 mean overhead", mustPricingParameters(t, &models.InferenceTask{TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16", MinVRAM: 16}).sdOverhead, 50)
	requireNear(t, "min_vram 40 mean overhead", mustPricingParameters(t, &models.InferenceTask{TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16", MinVRAM: 40}).sdOverhead, 40)
}

func TestAggregateRejectsReadyCountMismatch(t *testing.T) {
	initTaskPricingTestStore(t)
	var aggregate minVRAMAggregate
	if err := aggregate.applyChange(models.TaskTypeSD, true, false, executionParameters{sdOverhead: 10}, executionParameters{}); err == nil {
		t.Fatal("applyChange must reject removing from an empty aggregate")
	}
	if err := aggregate.applyChange(models.TaskTypeSD, true, true, executionParameters{sdOverhead: 10}, executionParameters{sdOverhead: 20}); err == nil {
		t.Fatal("applyChange must reject updating an empty aggregate")
	}
	aggregate.readyCount = -1
	if err := aggregate.applyChange(models.TaskTypeSD, false, true, executionParameters{}, executionParameters{sdOverhead: 20}); err == nil {
		t.Fatal("applyChange must reject negative readyCount")
	}

	model := "stabilityai/stable-diffusion-xl-base-1.0"
	record := sdTestRecord("A", 24, model, 20, 0.2, 10)
	key := keyFromRecord(record)
	if err := commitTestCalibration(key, &cachedGPUCalibration{record: record}); err != nil {
		t.Fatalf("commit calibration: %v", err)
	}
	mustPricingParameters(t, &models.InferenceTask{TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16", MinVRAM: 24})

	group := lookupGroup(key.modelKey())
	group.stateMu.Lock()
	group.aggregates[24].readyCount = 0
	group.stateMu.Unlock()

	updated := sdTestRecord("A", 24, model, 60, 0.6, 10)
	if err := commitTestCalibration(key, &cachedGPUCalibration{record: updated}); err == nil {
		t.Fatal("ready to ready commit must fail when the aggregate has no ready member")
	}
	unready := sdTestRecord("A", 24, model, 60, 0.6, 0)
	if err := commitTestCalibration(key, &cachedGPUCalibration{record: unready}); err == nil {
		t.Fatal("ready to unready commit must fail when the aggregate has no ready member")
	}
	if cached := testCalibration(t, key); cached.record.SDOverheadSeconds != 20 {
		t.Fatalf("failed commit must not change the stored record, got overhead %v", cached.record.SDOverheadSeconds)
	}

	group.stateMu.Lock()
	group.aggregates[24].readyCount = 1
	group.readyCount = 0
	group.stateMu.Unlock()
	if err := commitTestCalibration(key, &cachedGPUCalibration{record: unready}); err == nil {
		t.Fatal("ready commit must fail when the group readyCount is zero")
	}
}

func TestAggregateIncrementalVideoAndLLMTransitions(t *testing.T) {
	initTaskPricingTestStore(t)
	initial := initialExecutionParameters()
	filesHash := models.RequiredModelFilesHash(nil)

	videoModel := "wan-ai/wan2.1-t2v-14b"
	videoRecord := func(gpu string, overhead, rate float64, samples uint64) models.GPUExecutionCalibration {
		return models.GPUExecutionCalibration{
			TaskType: models.TaskTypeVideo, GPUName: gpu, GPUVram: 40,
			ModelName: videoModel, DType: "bfloat16",
			RequiredModelFilesHash: filesHash.Bytes(),
			VideoOverheadSeconds:   overhead, SecondsPerVideoUnit: rate,
			VideoFormulaVersion: videoFormulaVersion, VideoSuccessSamples: samples,
		}
	}
	videoA := videoRecord("A100", 20, 0.001, 10)
	videoB := videoRecord("H100", 40, 0.003, 10)
	for _, r := range []models.GPUExecutionCalibration{videoA, videoB} {
		if err := commitTestCalibration(keyFromRecord(r), &cachedGPUCalibration{record: r}); err != nil {
			t.Fatalf("commit video calibration: %v", err)
		}
	}
	videoTask := &models.InferenceTask{TaskType: models.TaskTypeVideo, ModelName: videoModel, DType: "bfloat16", MinVRAM: 24}
	gotVideo := mustPricingParameters(t, videoTask)
	requireNear(t, "video initial aggregate overhead", gotVideo.videoOverhead, 30)
	requireNear(t, "video initial aggregate rate", gotVideo.videoRate, 0.002)

	videoA = videoRecord("A100", 60, 0.005, 10)
	if err := commitTestCalibration(keyFromRecord(videoA), &cachedGPUCalibration{record: videoA}); err != nil {
		t.Fatalf("commit video update: %v", err)
	}
	videoLabels := aggregateMetricLabels(keyFromRecord(videoA).modelKey(), 24)
	gotVideo = mustPricingParameters(t, videoTask)
	requireNear(t, "video updated overhead", gotVideo.videoOverhead, 50)
	requireNear(t, "video updated rate", gotVideo.videoRate, 0.004)
	requireNear(t, "video metric overhead", gaugeValue(t, metrics.TaskPricingVideoOverheadSeconds.WithLabelValues(videoLabels...)), 50)
	requireNear(t, "video metric rate", gaugeValue(t, metrics.TaskPricingSecondsPerVideoUnit.WithLabelValues(videoLabels...)), 0.004)

	videoA.VideoSuccessSamples = 0
	videoB.VideoSuccessSamples = 0
	for _, r := range []models.GPUExecutionCalibration{videoA, videoB} {
		if err := commitTestCalibration(keyFromRecord(r), &cachedGPUCalibration{record: r}); err != nil {
			t.Fatalf("commit video unready: %v", err)
		}
	}
	gotVideo = mustPricingParameters(t, videoTask)
	requireNear(t, "video zero ready overhead", gotVideo.videoOverhead, initial.videoOverhead)
	requireNear(t, "video zero ready metric overhead", gaugeValue(t, metrics.TaskPricingVideoOverheadSeconds.WithLabelValues(videoLabels...)), initial.videoOverhead)

	llmModel := "qwen/qwen3.6-7b"
	llmRecord := func(gpu string, constant, out float64, samples uint64) models.GPUExecutionCalibration {
		return models.GPUExecutionCalibration{
			TaskType: models.TaskTypeLLM, GPUName: gpu, GPUVram: 40,
			ModelName: llmModel, DType: "bfloat16",
			RequiredModelFilesHash:   filesHash.Bytes(),
			LLMConstantSeconds:       constant,
			LLMSecondsPerInputByte:   0.0002,
			LLMSecondsPerOutputToken: out,
			LLMModelSwitchSeconds:    50,
			LLMSecondsPerImage:       4,
			LLMSecondsPerMegapixel:   8,
			LLMFormulaVersion:        llmFormulaVersion,
			LLMSuccessSamples:        samples,
		}
	}
	llmA := llmRecord("A100", 10, 0.1, 10)
	llmB := llmRecord("H100", 30, 0.3, 10)
	for _, r := range []models.GPUExecutionCalibration{llmA, llmB} {
		if err := commitTestCalibration(keyFromRecord(r), &cachedGPUCalibration{record: r}); err != nil {
			t.Fatalf("commit llm calibration: %v", err)
		}
	}
	llmTask := &models.InferenceTask{TaskType: models.TaskTypeLLM, ModelName: llmModel, DType: "bfloat16", MinVRAM: 24}
	gotLLM := mustPricingParameters(t, llmTask)
	requireNear(t, "llm aggregate constant", gotLLM.llm.constantSeconds, 20)
	requireNear(t, "llm aggregate output", gotLLM.llm.secondsPerOutputToken, 0.2)

	llmA = llmRecord("A100", 50, 0.5, 10)
	if err := commitTestCalibration(keyFromRecord(llmA), &cachedGPUCalibration{record: llmA}); err != nil {
		t.Fatalf("commit llm update: %v", err)
	}
	llmLabels := aggregateMetricLabels(keyFromRecord(llmA).modelKey(), 24)
	gotLLM = mustPricingParameters(t, llmTask)
	requireNear(t, "llm updated constant", gotLLM.llm.constantSeconds, 40)
	requireNear(t, "llm updated output", gotLLM.llm.secondsPerOutputToken, 0.4)
	requireNear(t, "llm metric constant", gaugeValue(t, metrics.TaskPricingLLMCoefficient.WithLabelValues(append([]string{"constant"}, llmLabels...)...)), 40)
	requireNear(t, "llm metric output", gaugeValue(t, metrics.TaskPricingLLMCoefficient.WithLabelValues(append([]string{"output"}, llmLabels...)...)), 0.4)
}

func TestCommitIsolatesOtherModelConfigurations(t *testing.T) {
	initTaskPricingTestStore(t)
	recordA := sdTestRecord("A100", 40, "org/model-a", 20, 0.2, 10)
	recordB := sdTestRecord("A100", 40, "org/model-b", 30, 0.3, 10)
	for _, r := range []models.GPUExecutionCalibration{recordA, recordB} {
		if err := commitTestCalibration(keyFromRecord(r), &cachedGPUCalibration{record: r}); err != nil {
			t.Fatalf("commit calibration: %v", err)
		}
	}
	taskA := &models.InferenceTask{TaskType: models.TaskTypeSD, ModelName: "org/model-a", DType: "bfloat16", MinVRAM: 24}
	taskB := &models.InferenceTask{TaskType: models.TaskTypeSD, ModelName: "org/model-b", DType: "bfloat16", MinVRAM: 24}
	mustPricingParameters(t, taskA)
	mustPricingParameters(t, taskB)

	recordB.SDOverheadSeconds, recordB.SecondsPerSDPixelStep = 90, 0.9
	if err := commitTestCalibration(keyFromRecord(recordB), &cachedGPUCalibration{record: recordB}); err != nil {
		t.Fatalf("commit model-b update: %v", err)
	}

	gotA := mustPricingParameters(t, taskA)
	requireNear(t, "model-a state overhead", gotA.sdOverhead, 20)
	requireNear(t, "model-a state rate", gotA.sdRate, 0.2)
	labelsA := aggregateMetricLabels(keyFromRecord(recordA).modelKey(), 24)
	requireNear(t, "model-a metric overhead", gaugeValue(t, metrics.TaskPricingSDOverheadSeconds.WithLabelValues(labelsA...)), 20)
	requireNear(t, "model-a metric rate", gaugeValue(t, metrics.TaskPricingSecondsPerSDPixelStep.WithLabelValues(labelsA...)), 0.2)
}

func TestGPUMetricLabelChangeDeletesPreviousSeries(t *testing.T) {
	initTaskPricingTestStore(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	record := sdTestRecord("A", 24, model, 20, 0.2, 10)
	record.MinVRAMRequirement, record.MaxVRAMRequirement = 8, 24
	key := keyFromRecord(record)
	if err := commitTestCalibration(key, &cachedGPUCalibration{record: record}); err != nil {
		t.Fatalf("commit calibration: %v", err)
	}

	record.MaxVRAMRequirement = 32
	if err := commitTestCalibration(key, &cachedGPUCalibration{record: record}); err != nil {
		t.Fatalf("commit calibration: %v", err)
	}

	checks := []struct {
		name      string
		collector prometheus.Collector
		want      int
	}{
		{"sd overhead", metrics.GPUExecutionSDOverheadSeconds, 1},
		{"sd rate", metrics.GPUExecutionSecondsPerSDPixelStep, 1},
		{"video overhead", metrics.GPUExecutionVideoOverheadSeconds, 1},
		{"video rate", metrics.GPUExecutionSecondsPerVideoUnit, 1},
		{"llm coefficient", metrics.GPUExecutionLLMCoefficient, 6},
		{"samples", metrics.GPUExecutionCalibrationSamples, 1},
	}
	for _, check := range checks {
		if got := seriesCount(check.collector); got != check.want {
			t.Fatalf("%s series count = %d, want %d", check.name, got, check.want)
		}
	}
	requireNear(t, "current series overhead", gaugeValue(t, metrics.GPUExecutionSDOverheadSeconds.WithLabelValues(gpuMetricLabels(key.modelKey(), record)...)), 20)
}

func TestQueriesNotBlockedByCalibrationOrMetricLocks(t *testing.T) {
	initTaskPricingTestStore(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	record := sdTestRecord("A", 24, model, 20, 0.2, 10)
	key := keyFromRecord(record)
	if err := commitTestCalibration(key, &cachedGPUCalibration{record: record}); err != nil {
		t.Fatalf("commit calibration: %v", err)
	}
	task := &models.InferenceTask{TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16", MinVRAM: 24}
	mustPricingParameters(t, task)

	group := lookupGroup(key.modelKey())
	group.calibrationMu.Lock()
	group.metricsMu.Lock()
	defer group.calibrationMu.Unlock()
	defer group.metricsMu.Unlock()

	type queryResult struct {
		parameters executionParameters
		err        error
	}
	results := make(chan queryResult, 1)
	go func() {
		parameters, err := getTaskPricingParameters(task)
		results <- queryResult{parameters: parameters, err: err}
	}()
	select {
	case result := <-results:
		if result.err != nil {
			t.Fatalf("query pricing parameters: %v", result.err)
		}
		requireNear(t, "aggregate overhead", result.parameters.sdOverhead, 20)
	case <-time.After(5 * time.Second):
		t.Fatal("aggregate query waited for the calibration or metrics lock")
	}

	if cached, ok := readyCalibration(key.modelKey(), key.hardwareKey()); !ok || cached.SDOverheadSeconds != 20 {
		t.Fatalf("ready record query returned %+v, %v", cached, ok)
	}
}

func TestConcurrentCalibrationsAndAggregateCreationMatchState(t *testing.T) {
	initTaskPricingTestStore(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	gpus := []struct {
		name string
		vram uint64
	}{{"A", 16}, {"B", 24}, {"C", 40}}
	minVRAMs := []uint64{8, 16, 24, 32, 40}

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				gpu := gpus[(worker+i)%len(gpus)]
				samples := uint64(10)
				if i%5 == 0 {
					samples = 0
				}
				record := sdTestRecord(gpu.name, gpu.vram, model,
					float64(10+(worker*100+i)%13), float64(1+(worker+i)%7)/10, samples)
				if err := commitTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record}); err != nil {
					errs <- err
					return
				}
			}
		}(worker)
	}
	for reader := 0; reader < 2; reader++ {
		wg.Add(1)
		go func(reader int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				task := &models.InferenceTask{
					TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16",
					MinVRAM: minVRAMs[(reader+i)%len(minVRAMs)],
				}
				if _, err := getTaskPricingParameters(task); err != nil {
					errs <- err
					return
				}
			}
		}(reader)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent pricing: %v", err)
	}

	modelKey := sdTestModelKey(model)
	group := lookupGroup(modelKey)
	if group == nil {
		t.Fatal("model calibration group not found")
	}
	group.stateMu.RLock()
	defer group.stateMu.RUnlock()
	for vramDemand, aggregate := range group.aggregates {
		labels := aggregateMetricLabels(modelKey, vramDemand)
		requireNear(t, fmt.Sprintf("aggregate %d overhead metric", vramDemand),
			gaugeValue(t, metrics.TaskPricingSDOverheadSeconds.WithLabelValues(labels...)), aggregate.mean.sdOverhead)
		requireNear(t, fmt.Sprintf("aggregate %d rate metric", vramDemand),
			gaugeValue(t, metrics.TaskPricingSecondsPerSDPixelStep.WithLabelValues(labels...)), aggregate.mean.sdRate)
	}
	for _, cached := range group.byGPU {
		labels := gpuMetricLabels(modelKey, cached.record)
		requireNear(t, "gpu overhead metric", gaugeValue(t, metrics.GPUExecutionSDOverheadSeconds.WithLabelValues(labels...)), cached.record.SDOverheadSeconds)
		requireNear(t, "gpu rate metric", gaugeValue(t, metrics.GPUExecutionSecondsPerSDPixelStep.WithLabelValues(labels...)), cached.record.SecondsPerSDPixelStep)
	}
}

func TestConcurrentFullCalibrationPipelineMatchesStateAndMetrics(t *testing.T) {
	initTaskPricingTestStore(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	gpus := []struct {
		name string
		vram uint64
	}{{"A", 16}, {"B", 24}, {"C", 40}}
	minVRAMs := []uint64{8, 16, 24, 32, 40}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				gpu := gpus[(worker+i)%len(gpus)]
				units := uint64(512*512) * uint64(1+(worker+i)%4)
				minVRAM := minVRAMs[(worker+i)%len(minVRAMs)]
				if minVRAM > gpu.vram {
					minVRAM = gpu.vram
				}
				taskID := fmt.Sprintf("full-cal-%d-%d", worker, i)
				CaptureTaskExecutionGPUSnapshot(taskID, gpu.name, gpu.vram)
				task := &models.InferenceTask{
					TaskIDCommitment: taskID,
					TaskType:         models.TaskTypeSD,
					Status:           models.TaskValidated,
					ModelName:        model,
					DType:            "bfloat16",
					MinVRAM:          minVRAM,
					SDUnits:          &units,
					StartTime:        sql.NullTime{Time: start, Valid: true},
					ScoreReadyTime:   sql.NullTime{Time: start.Add(time.Duration(25+(worker*17+i)%35) * time.Second), Valid: true},
				}
				if err := CalibrateValidatedSDTask(task); err != nil {
					errs <- err
					return
				}
				DeleteTaskExecutionGPUSnapshot(taskID)
			}
		}(worker)
	}
	for reader := 0; reader < 3; reader++ {
		wg.Add(1)
		go func(reader int) {
			defer wg.Done()
			baseUnits := uint64(512 * 512)
			for i := 0; i < 120; i++ {
				minVRAM := minVRAMs[(reader+i)%len(minVRAMs)]
				task := &models.InferenceTask{
					TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16",
					MinVRAM: minVRAM, SDUnits: &baseUnits,
				}
				if _, err := getTaskPricingParameters(task); err != nil {
					errs <- err
					return
				}
				gpu := gpus[(reader+i)%len(gpus)]
				if _, err := DescribeExecutionTimeout(task, gpu.name, gpu.vram); err != nil {
					errs <- err
					return
				}
			}
		}(reader)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent full calibration pipeline: %v", err)
	}

	modelKey := sdTestModelKey(model)
	group := lookupGroup(modelKey)
	if group == nil {
		t.Fatal("model calibration group not found")
	}
	group.stateMu.RLock()
	defer group.stateMu.RUnlock()
	if got := seriesCount(metrics.GPUExecutionCalibrationSamples); got != len(group.byGPU) {
		t.Fatalf("GPU sample series count = %d, want %d without stale dynamic VRAM series", got, len(group.byGPU))
	}
	for vramDemand, aggregate := range group.aggregates {
		labels := aggregateMetricLabels(modelKey, vramDemand)
		requireNear(t, fmt.Sprintf("aggregate %d overhead metric", vramDemand),
			gaugeValue(t, metrics.TaskPricingSDOverheadSeconds.WithLabelValues(labels...)), aggregate.mean.sdOverhead)
		requireNear(t, fmt.Sprintf("aggregate %d rate metric", vramDemand),
			gaugeValue(t, metrics.TaskPricingSecondsPerSDPixelStep.WithLabelValues(labels...)), aggregate.mean.sdRate)
	}
	for _, cached := range group.byGPU {
		labels := gpuMetricLabels(modelKey, cached.record)
		requireNear(t, "gpu overhead metric", gaugeValue(t, metrics.GPUExecutionSDOverheadSeconds.WithLabelValues(labels...)), cached.record.SDOverheadSeconds)
		requireNear(t, "gpu rate metric", gaugeValue(t, metrics.GPUExecutionSecondsPerSDPixelStep.WithLabelValues(labels...)), cached.record.SecondsPerSDPixelStep)
		requireNear(t, "gpu samples metric", gaugeValue(t, metrics.GPUExecutionCalibrationSamples.WithLabelValues(labels...)), float64(cached.record.SDSuccessSamples))
	}
}

func TestIncrementalAggregateMatchesFullRecompute(t *testing.T) {
	initTaskPricingTestStore(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	gpus := []struct {
		name string
		vram uint64
	}{{"A", 24}, {"B", 32}, {"C", 48}}
	for _, gpu := range gpus {
		record := sdTestRecord(gpu.name, gpu.vram, model, 10, 0.1, 10)
		if err := commitTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record}); err != nil {
			t.Fatalf("commit calibration: %v", err)
		}
	}
	modelKey := sdTestModelKey(model)
	mustPricingParameters(t, &models.InferenceTask{TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16", MinVRAM: 24})

	for i := 0; i < 1000; i++ {
		gpu := gpus[i%len(gpus)]
		record := sdTestRecord(gpu.name, gpu.vram, model, float64(10+i%17)*1.37, float64(1+i%11)*0.0137, 10)
		if err := commitTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record}); err != nil {
			t.Fatalf("commit calibration: %v", err)
		}
	}

	group := lookupGroup(modelKey)
	group.stateMu.RLock()
	var overheadSum, rateSum float64
	count := 0
	for hw, cached := range group.byGPU {
		if hw.vram >= 24 && calibrationReady(&cached.record, models.TaskTypeSD) {
			overheadSum += cached.record.SDOverheadSeconds
			rateSum += cached.record.SecondsPerSDPixelStep
			count++
		}
	}
	mean := group.aggregates[24].mean
	group.stateMu.RUnlock()

	requireNear(t, "full recompute overhead", mean.sdOverhead, overheadSum/float64(count))
	requireNear(t, "full recompute rate", mean.sdRate, rateSum/float64(count))
}
