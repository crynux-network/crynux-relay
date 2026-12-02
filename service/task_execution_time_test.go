package service

import (
	"crynux_relay/config"
	"crynux_relay/metrics"
	"crynux_relay/models"
	"fmt"
	"math"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func putTestCalibration(record models.GPUExecutionCalibration) {
	if len(record.RequiredModelFilesHash) == 0 {
		empty := models.RequiredModelFilesHash(nil)
		record.RequiredModelFilesHash = empty.Bytes()
	}
	storeTestCalibration(keyFromRecord(record), &cachedGPUCalibration{record: record})
}

func storeTestCalibration(key gpuCalibrationKey, cached *cachedGPUCalibration) {
	if err := storeCalibration(key, cached); err != nil {
		panic(err)
	}
}

func storeTestSnapshot(taskIDCommitment string, snapshot executionGPUSnapshot) {
	globalTaskPricing.snapshotsMu.Lock()
	defer globalTaskPricing.snapshotsMu.Unlock()
	globalTaskPricing.snapshots[taskIDCommitment] = snapshot
}

// commitTestCalibration commits cached through the same locks as a calibration
// sample, so the GPU and aggregate metrics are published.
func commitTestCalibration(key gpuCalibrationKey, cached *cachedGPUCalibration) error {
	group := getOrCreateGroup(key.modelKey())
	group.calibrationMu.Lock()
	defer group.calibrationMu.Unlock()
	return group.commit(key.hardwareKey(), cached)
}

func sdTestRecord(gpuName string, gpuVram uint64, modelName string, overhead, rate float64, samples uint64) models.GPUExecutionCalibration {
	return models.GPUExecutionCalibration{
		TaskType: models.TaskTypeSD, GPUName: gpuName, GPUVram: gpuVram,
		ModelName: modelName, DType: "bfloat16",
		RequiredModelFilesHash: models.RequiredModelFilesHash(nil).Bytes(),
		SDOverheadSeconds:      overhead, SDFormulaVersion: sdFormulaVersion,
		SecondsPerSDPixelStep: rate, SDSuccessSamples: samples,
	}
}

func gaugeValue(t *testing.T, gauge prometheus.Gauge) float64 {
	t.Helper()
	value := &dto.Metric{}
	if err := gauge.Write(value); err != nil {
		t.Fatalf("write gauge: %v", err)
	}
	return value.GetGauge().GetValue()
}

func seriesCount(collector prometheus.Collector) int {
	metricsCh := make(chan prometheus.Metric)
	go func() {
		collector.Collect(metricsCh)
		close(metricsCh)
	}()
	count := 0
	for range metricsCh {
		count++
	}
	return count
}

func sdTestModelKey(modelName string) modelCalibrationKey {
	return keyFromRecord(sdTestRecord("", 0, modelName, 0, 0, 0)).modelKey()
}

func aggregateMetricLabels(key modelCalibrationKey, vramDemand uint64) []string {
	return []string{
		key.modelName, key.dtype, key.requiredModelFilesHash.Hex(), key.quantizationConfigHash.Hex(),
		fmt.Sprint(vramDemand),
	}
}

func gpuMetricLabels(key modelCalibrationKey, record models.GPUExecutionCalibration) []string {
	return []string{
		metrics.TaskTypeLabel(key.taskType), record.GPUName, fmt.Sprint(record.GPUVram),
		key.modelName, key.dtype, key.requiredModelFilesHash.Hex(), key.quantizationConfigHash.Hex(),
		fmt.Sprint(record.MinVRAMRequirement), fmt.Sprint(record.MaxVRAMRequirement),
	}
}

func requireNear(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9*math.Max(1, math.Abs(want)) {
		t.Fatalf("%s: got %v, want %v", name, got, want)
	}
}

func testCalibration(t *testing.T, key gpuCalibrationKey) *cachedGPUCalibration {
	t.Helper()
	group := lookupGroup(key.modelKey())
	if group == nil {
		t.Fatalf("calibration record %+v not found", key)
	}
	group.stateMu.RLock()
	defer group.stateMu.RUnlock()
	cached, ok := group.byGPU[key.hardwareKey()]
	if !ok {
		t.Fatalf("calibration record %+v not found", key)
	}
	return cached
}

func testCalibrations() []*cachedGPUCalibration {
	result := make([]*cachedGPUCalibration, 0)
	for _, group := range calibrationGroups() {
		group.stateMu.RLock()
		for _, cached := range group.byGPU {
			result = append(result, cached)
		}
		group.stateMu.RUnlock()
	}
	return result
}

// The execution-time helpers pass no model entries, so the resolved
// RequiredModelFilesHash is the empty-set hash used by putTestCalibration and
// by tasks without RequiredModelFileHashes.
func mustSDCoefficients(t *testing.T, query TaskExecutionTimeQuery) SDExecutionTimeCoefficients {
	t.Helper()
	coefficients, err := GetSDExecutionTimeCoefficients(t.Context(), nil, query, nil)
	if err != nil {
		t.Fatalf("get SD coefficients: %v", err)
	}
	return coefficients
}

func mustLLMCoefficients(t *testing.T, query TaskExecutionTimeQuery) LLMExecutionTimeCoefficients {
	t.Helper()
	coefficients, err := GetLLMExecutionTimeCoefficients(t.Context(), nil, query, nil)
	if err != nil {
		t.Fatalf("get LLM coefficients: %v", err)
	}
	return coefficients
}

func mustPricingParameters(t *testing.T, task *models.InferenceTask) executionParameters {
	t.Helper()
	parameters, err := getTaskPricingParameters(task)
	if err != nil {
		t.Fatalf("get task pricing parameters: %v", err)
	}
	return parameters
}

func TestGetSDExecutionTimeCoefficientsMinVRAMMatchesPricing(t *testing.T) {
	initTaskPricingTestStore(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	putTestCalibration(models.GPUExecutionCalibration{
		TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 24,
		ModelName: model, DType: "bfloat16",
		SDOverheadSeconds: 30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.1, SDSuccessSamples: 10,
	})
	putTestCalibration(models.GPUExecutionCalibration{
		TaskType: models.TaskTypeSD, GPUName: "B", GPUVram: 48,
		ModelName: model, DType: "bfloat16",
		SDOverheadSeconds: 30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.3, SDSuccessSamples: 10,
	})

	query := TaskExecutionTimeQuery{ModelName: model, DType: "bfloat16", MinVRAM: 24}
	got := mustSDCoefficients(t, query)
	want := mustPricingParameters(t, &models.InferenceTask{
		TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16", MinVRAM: 24,
	})
	if got.SecondsPerSDPixelStep != want.sdRate {
		t.Fatalf("expected sd rate %g, got %g", want.sdRate, got.SecondsPerSDPixelStep)
	}
	if got.OverheadSeconds != want.sdOverhead {
		t.Fatalf("expected overhead %g, got %g", want.sdOverhead, got.OverheadSeconds)
	}
}

func TestGetSDExecutionTimeCoefficientsGPUMatchesPricing(t *testing.T) {
	initTaskPricingTestStore(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	gpuName := "NVIDIA GeForce RTX 4090"
	putTestCalibration(models.GPUExecutionCalibration{
		TaskType: models.TaskTypeSD, GPUName: gpuName, GPUVram: 24,
		ModelName: model, DType: "bfloat16",
		SDOverheadSeconds: 30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.2, SDSuccessSamples: 10,
	})
	putTestCalibration(models.GPUExecutionCalibration{
		TaskType: models.TaskTypeSD, GPUName: "Other", GPUVram: 24,
		ModelName: model, DType: "bfloat16",
		SDOverheadSeconds: 30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.8, SDSuccessSamples: 10,
	})

	query := TaskExecutionTimeQuery{ModelName: model, DType: "bfloat16", GPUName: gpuName, GPUVRAM: 24}
	got := mustSDCoefficients(t, query)
	want := mustPricingParameters(t, &models.InferenceTask{
		TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16",
		RequiredGPU: gpuName, RequiredGPUVRAM: 24,
	})
	if got.SecondsPerSDPixelStep != want.sdRate {
		t.Fatalf("expected sd rate %g, got %g", want.sdRate, got.SecondsPerSDPixelStep)
	}
	if got.OverheadSeconds != want.sdOverhead {
		t.Fatalf("expected overhead %g, got %g", want.sdOverhead, got.OverheadSeconds)
	}
}

func TestGetExecutionTimeCoefficientsUnreadyRecordsUseInitial(t *testing.T) {
	initTaskPricingTestStore(t)
	initial := initialExecutionParameters()
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	putTestCalibration(models.GPUExecutionCalibration{
		TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 24,
		ModelName: model, DType: "float16",
		SDOverheadSeconds: 99, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.9, SDSuccessSamples: 9,
	})

	sd := mustSDCoefficients(t, TaskExecutionTimeQuery{ModelName: model, DType: "float16", MinVRAM: 24})
	if sd.OverheadSeconds != initial.sdOverhead || sd.SecondsPerSDPixelStep != initial.sdRate {
		t.Fatalf("unready SD record must not be used: got %+v, want initial %+v", sd, initial)
	}
}

func TestMinVRAMPricingCachesAggregateOnlyForReadyRecords(t *testing.T) {
	initTaskPricingTestStore(t)
	initial := initialExecutionParameters()
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	task := &models.InferenceTask{TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16", MinVRAM: 24}
	putTestCalibration(models.GPUExecutionCalibration{
		TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 24,
		ModelName: model, DType: "bfloat16",
		SDOverheadSeconds: 99, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.9, SDSuccessSamples: 9,
	})

	parameters := mustPricingParameters(t, task)
	if parameters.sdOverhead != initial.sdOverhead || parameters.sdRate != initial.sdRate {
		t.Fatalf("expected initial parameters without ready records, got %+v", parameters)
	}
	if count := testAggregateCount(); count != 0 {
		t.Fatalf("initial parameters must not create aggregate entries, got %d", count)
	}

	putTestCalibration(models.GPUExecutionCalibration{
		TaskType: models.TaskTypeSD, GPUName: "B", GPUVram: 24,
		ModelName: model, DType: "bfloat16",
		SDOverheadSeconds: 20, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.2, SDSuccessSamples: 10,
	})
	parameters = mustPricingParameters(t, task)
	if parameters.sdOverhead != 20 || parameters.sdRate != 0.2 {
		t.Fatalf("expected ready record parameters, got %+v", parameters)
	}
	if count := testAggregateCount(); count != 1 {
		t.Fatalf("expected one aggregate entry for ready records, got %d", count)
	}
}

func testAggregateCount() int {
	count := 0
	for _, group := range calibrationGroups() {
		group.stateMu.RLock()
		count += len(group.aggregates)
		group.stateMu.RUnlock()
	}
	return count
}

func testGroupReadySummary(t *testing.T, key modelCalibrationKey) (int, uint64) {
	t.Helper()
	group := lookupGroup(key)
	if group == nil {
		t.Fatalf("model calibration group %+v not found", key)
	}
	group.stateMu.RLock()
	defer group.stateMu.RUnlock()
	return group.readyCount, group.maxReadyGPUVram
}

func TestMinVRAMPricingUsesOnlyExactModelGroup(t *testing.T) {
	initTaskPricingTestStore(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	filesHash := models.Hash32{1}
	otherFilesHash := models.Hash32{2}
	otherQuantization := models.Hash32{3}
	for _, record := range []models.GPUExecutionCalibration{
		{
			TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 24, ModelName: model, DType: "bfloat16",
			RequiredModelFilesHash: filesHash.Bytes(),
			SDOverheadSeconds:      20, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.2, SDSuccessSamples: 10,
		},
		{
			TaskType: models.TaskTypeSD, GPUName: "B", GPUVram: 48, ModelName: model, DType: "bfloat16",
			RequiredModelFilesHash: filesHash.Bytes(),
			SDOverheadSeconds:      40, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.4, SDSuccessSamples: 10,
		},
		{
			TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 24, ModelName: model, DType: "bfloat16",
			RequiredModelFilesHash: otherFilesHash.Bytes(),
			SDOverheadSeconds:      90, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.9, SDSuccessSamples: 10,
		},
		{
			TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 24, ModelName: model, DType: "float16",
			RequiredModelFilesHash: filesHash.Bytes(),
			SDOverheadSeconds:      80, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.8, SDSuccessSamples: 10,
		},
		{
			TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 24, ModelName: model, DType: "bfloat16",
			RequiredModelFilesHash: filesHash.Bytes(), QuantizationConfigHash: otherQuantization.Bytes(),
			SDOverheadSeconds: 70, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.7, SDSuccessSamples: 10,
		},
	} {
		putTestCalibration(record)
	}

	task := &models.InferenceTask{TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16", MinVRAM: 24}
	parameters := getTaskPricingParametersWithFilesHash(task, filesHash)
	if math.Abs(parameters.sdOverhead-30) > 1e-12 || math.Abs(parameters.sdRate-0.3) > 1e-12 {
		t.Fatalf("expected average of the exact model group only, got %+v", parameters)
	}
	task.MinVRAM = 40
	parameters = getTaskPricingParametersWithFilesHash(task, filesHash)
	if parameters.sdOverhead != 40 || parameters.sdRate != 0.4 {
		t.Fatalf("expected only GPUs with VRAM >= MinVRAM, got %+v", parameters)
	}
	if count := testAggregateCount(); count != 2 {
		t.Fatalf("expected two aggregate entries, got %d", count)
	}
}

func TestMinVRAMPricingWithoutQualifyingReadyRecordCreatesNoAggregate(t *testing.T) {
	initTaskPricingTestStore(t)
	initial := initialExecutionParameters()
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	filesHash := models.Hash32{1}
	putTestCalibration(models.GPUExecutionCalibration{
		TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 24, ModelName: model, DType: "bfloat16",
		RequiredModelFilesHash: filesHash.Bytes(),
		SDOverheadSeconds:      20, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.2, SDSuccessSamples: 10,
	})
	putTestCalibration(models.GPUExecutionCalibration{
		TaskType: models.TaskTypeSD, GPUName: "B", GPUVram: 80, ModelName: model, DType: "bfloat16",
		RequiredModelFilesHash: filesHash.Bytes(),
		SDOverheadSeconds:      90, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.9, SDSuccessSamples: 9,
	})
	modelKey := modelCalibrationKey{
		taskType: models.TaskTypeSD, modelName: model, dtype: "bfloat16", requiredModelFilesHash: filesHash,
	}
	readyCount, maxReadyGPUVram := testGroupReadySummary(t, modelKey)
	if readyCount != 1 || maxReadyGPUVram != 24 {
		t.Fatalf("ready summary = (%d, %d), want (1, 24)", readyCount, maxReadyGPUVram)
	}

	for _, task := range []*models.InferenceTask{
		{TaskType: models.TaskTypeSD, ModelName: model, DType: "bfloat16", MinVRAM: 40},
		{TaskType: models.TaskTypeSD, ModelName: "unknown/model", DType: "bfloat16", MinVRAM: 24},
	} {
		parameters := getTaskPricingParametersWithFilesHash(task, filesHash)
		if parameters.sdOverhead != initial.sdOverhead || parameters.sdRate != initial.sdRate {
			t.Fatalf("expected initial parameters for %+v, got %+v", task, parameters)
		}
	}
	if count := testAggregateCount(); count != 0 {
		t.Fatalf("initial parameters must not create aggregate entries, got %d", count)
	}
}

func TestCalibrationReadyTransitionUpdatesGroupSummaryAndAggregates(t *testing.T) {
	initTaskPricingTestStore(t)
	initial := initialExecutionParameters()
	task := &models.InferenceTask{TaskType: models.TaskTypeSD, DType: "float16", MinVRAM: 40, TaskArgs: testSDPricingTaskArgs}
	modelKey := modelCalibrationKey{
		taskType: models.TaskTypeSD, dtype: "float16", requiredModelFilesHash: models.RequiredModelFilesHash(nil),
	}
	warmup := config.GetConfig().Task.Pricing.Calibration.CalibrationWarmupSuccessSamples
	units := uint64(512 * 512)

	for i := uint64(0); i+1 < warmup; i++ {
		calibrateTestSDSample(t, fmt.Sprintf("sd-warmup-%d", i), units, 60, "A100", 40)
	}
	if readyCount, _ := testGroupReadySummary(t, modelKey); readyCount != 0 {
		t.Fatalf("ready count before warmup = %d, want 0", readyCount)
	}
	parameters := mustPricingParameters(t, task)
	if parameters.sdOverhead != initial.sdOverhead || parameters.sdRate != initial.sdRate {
		t.Fatalf("expected initial parameters before warmup, got %+v", parameters)
	}
	if count := testAggregateCount(); count != 0 {
		t.Fatalf("expected no aggregate before warmup, got %d", count)
	}

	calibrateTestSDSample(t, "sd-warmup-last", units, 60, "A100", 40)
	readyCount, maxReadyGPUVram := testGroupReadySummary(t, modelKey)
	if readyCount != 1 || maxReadyGPUVram != 40 {
		t.Fatalf("ready summary = (%d, %d), want (1, 40)", readyCount, maxReadyGPUVram)
	}
	readyRecord := testCalibration(t, gpuCalibrationKey{
		taskType: models.TaskTypeSD, name: "A100", vram: 40, dtype: "float16",
		requiredModelFilesHash: models.RequiredModelFilesHash(nil),
	}).record
	parameters = mustPricingParameters(t, task)
	if parameters.sdOverhead != readyRecord.SDOverheadSeconds || parameters.sdRate != readyRecord.SecondsPerSDPixelStep {
		t.Fatalf("expected ready record parameters, got %+v", parameters)
	}

	calibrateTestSDSample(t, "sd-after-ready", 4*units, 120, "A100", 40)
	updated := testCalibration(t, gpuCalibrationKey{
		taskType: models.TaskTypeSD, name: "A100", vram: 40, dtype: "float16",
		requiredModelFilesHash: models.RequiredModelFilesHash(nil),
	}).record
	parameters = mustPricingParameters(t, task)
	if parameters.sdOverhead != updated.SDOverheadSeconds || parameters.sdRate != updated.SecondsPerSDPixelStep {
		t.Fatalf("aggregate was not recomputed after calibration: got %+v, want record %+v", parameters, updated)
	}
}

func TestGetExecutionTimeCoefficientsUnknownModelUsesInitial(t *testing.T) {
	initTaskPricingTestStore(t)
	initial := initialExecutionParameters()

	sd := mustSDCoefficients(t, TaskExecutionTimeQuery{ModelName: "unknown/sd", DType: "float16", MinVRAM: 24})
	if sd.OverheadSeconds != initial.sdOverhead || sd.SecondsPerSDPixelStep != initial.sdRate {
		t.Fatalf("unexpected unknown SD coefficients: %+v", sd)
	}

	llm := mustLLMCoefficients(t, TaskExecutionTimeQuery{ModelName: "unknown/llm", DType: "float16", MinVRAM: 24})
	if llm.ConstantSeconds != initial.llm.constantSeconds ||
		llm.SecondsPerInputToken != initial.llm.secondsPerInputByte*llmInputBytesPerPublicToken ||
		llm.SecondsPerOutputToken != initial.llm.secondsPerOutputToken ||
		llm.ModelSwitchSeconds != initial.llm.modelSwitchSeconds ||
		llm.SecondsPerImage != initial.llm.secondsPerImage ||
		llm.SecondsPerMegapixel != initial.llm.secondsPerMegapixel {
		t.Fatalf("unexpected unknown LLM coefficients: %+v", llm)
	}
}

func TestGetLLMExecutionTimeCoefficientsConvertsInputByteToToken(t *testing.T) {
	initTaskPricingTestStore(t)
	model := "qwen/qwen3.6-7b"
	putTestCalibration(models.GPUExecutionCalibration{
		TaskType: models.TaskTypeLLM, GPUName: "A", GPUVram: 24,
		ModelName: model, DType: "bfloat16",
		LLMConstantSeconds: 11, LLMSecondsPerInputByte: 0.0002, LLMSecondsPerOutputToken: 0.3,
		LLMModelSwitchSeconds: 40, LLMSecondsPerImage: 7, LLMSecondsPerMegapixel: 9,
		LLMFormulaVersion: llmFormulaVersion, LLMSuccessSamples: 10,
	})

	got := mustLLMCoefficients(t, TaskExecutionTimeQuery{ModelName: model, DType: "bfloat16", MinVRAM: 24})
	want := mustPricingParameters(t, &models.InferenceTask{
		TaskType: models.TaskTypeLLM, ModelName: model, DType: "bfloat16", MinVRAM: 24,
	})
	if got.ConstantSeconds != want.llm.constantSeconds ||
		got.SecondsPerOutputToken != want.llm.secondsPerOutputToken ||
		got.ModelSwitchSeconds != want.llm.modelSwitchSeconds ||
		got.SecondsPerImage != want.llm.secondsPerImage ||
		got.SecondsPerMegapixel != want.llm.secondsPerMegapixel {
		t.Fatalf("LLM coefficients diverged from pricing parameters: got %+v want %+v", got, want.llm)
	}
	if got.SecondsPerInputToken != want.llm.secondsPerInputByte*4 {
		t.Fatalf("expected seconds_per_input_token %g, got %g", want.llm.secondsPerInputByte*4, got.SecondsPerInputToken)
	}
}

func TestGetSDExecutionTimeCoefficientsExplicitDTypeMatchesOnlyThatRecord(t *testing.T) {
	initTaskPricingTestStore(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	putTestCalibration(models.GPUExecutionCalibration{
		TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 24,
		ModelName: model, DType: "float16",
		SDOverheadSeconds: 30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.1, SDSuccessSamples: 10,
	})
	putTestCalibration(models.GPUExecutionCalibration{
		TaskType: models.TaskTypeSD, GPUName: "A", GPUVram: 24,
		ModelName: model, DType: "bfloat16",
		SDOverheadSeconds: 30, SDFormulaVersion: sdFormulaVersion, SecondsPerSDPixelStep: 0.5, SDSuccessSamples: 10,
	})

	explicit := mustSDCoefficients(t, TaskExecutionTimeQuery{
		ModelName: model, DType: "bfloat16", MinVRAM: 24,
	})
	if math.Abs(explicit.SecondsPerSDPixelStep-0.5) > 1e-12 {
		t.Fatalf("expected bfloat16 rate 0.5, got %g", explicit.SecondsPerSDPixelStep)
	}

	other := mustSDCoefficients(t, TaskExecutionTimeQuery{ModelName: model, DType: "float16", MinVRAM: 24})
	if math.Abs(other.SecondsPerSDPixelStep-0.1) > 1e-12 {
		t.Fatalf("expected float16 rate 0.1, got %g", other.SecondsPerSDPixelStep)
	}
}

func TestGetLLMExecutionTimeCoefficientsGPUMatchesPricing(t *testing.T) {
	initTaskPricingTestStore(t)
	model := "qwen/qwen3.6-7b"
	gpuName := "NVIDIA GeForce RTX 4090"
	quantizationHash := models.Hash32{4}
	putTestCalibration(models.GPUExecutionCalibration{
		TaskType: models.TaskTypeLLM, GPUName: gpuName, GPUVram: 24,
		ModelName: model, DType: "bfloat16", QuantizationConfigHash: quantizationHash.Bytes(),
		LLMConstantSeconds: 12, LLMSecondsPerInputByte: 0.0003, LLMSecondsPerOutputToken: 0.2,
		LLMModelSwitchSeconds: 50, LLMSecondsPerImage: 8, LLMSecondsPerMegapixel: 6,
		LLMFormulaVersion: llmFormulaVersion, LLMSuccessSamples: 10,
	})

	query := TaskExecutionTimeQuery{
		ModelName: model, GPUName: gpuName, GPUVRAM: 24, DType: "bfloat16", QuantizationConfigHash: quantizationHash,
	}
	got := mustLLMCoefficients(t, query)
	want := mustPricingParameters(t, &models.InferenceTask{
		TaskType: models.TaskTypeLLM, ModelName: model, DType: "bfloat16",
		QuantizationConfigHash: quantizationHash.Bytes(), RequiredGPU: gpuName, RequiredGPUVRAM: 24,
	})
	if got.SecondsPerInputToken != want.llm.secondsPerInputByte*llmInputBytesPerPublicToken {
		t.Fatalf("expected token coefficient %g, got %g", want.llm.secondsPerInputByte*llmInputBytesPerPublicToken, got.SecondsPerInputToken)
	}
	if got.ConstantSeconds != want.llm.constantSeconds {
		t.Fatalf("expected constant %g, got %g", want.llm.constantSeconds, got.ConstantSeconds)
	}
}
