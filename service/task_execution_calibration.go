package service

import (
	"context"
	"crynux_relay/config"
	"crynux_relay/metrics"
	"crynux_relay/models"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"gonum.org/v1/gonum/mat"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type gpuCalibrationKey struct {
	taskType  models.TaskType
	name      string
	vram      uint64
	modelName string
	dtype     string
	// requiredModelFilesHash and quantizationConfigHash identify the exact
	// model files and the quantization configuration of the calibrated execution.
	requiredModelFilesHash models.Hash32
	quantizationConfigHash models.Hash32
}

// modelCalibrationKey identifies the exact model execution configuration that
// groups the calibration records of every GPU.
type modelCalibrationKey struct {
	taskType               models.TaskType
	modelName              string
	dtype                  string
	requiredModelFilesHash models.Hash32
	quantizationConfigHash models.Hash32
}

type gpuHardwareKey struct {
	name string
	vram uint64
}

func (key gpuCalibrationKey) modelKey() modelCalibrationKey {
	return modelCalibrationKey{
		taskType:               key.taskType,
		modelName:              key.modelName,
		dtype:                  key.dtype,
		requiredModelFilesHash: key.requiredModelFilesHash,
		quantizationConfigHash: key.quantizationConfigHash,
	}
}

func (key gpuCalibrationKey) hardwareKey() gpuHardwareKey {
	return gpuHardwareKey{name: key.name, vram: key.vram}
}

// modelCalibrationGroup holds the calibration records of one model execution
// configuration. readyCount and maxReadyGPUVram summarize its ready records so
// a min_vram lookup without a usable ready record returns without iterating.
type modelCalibrationGroup struct {
	byGPU           map[gpuHardwareKey]*cachedGPUCalibration
	readyCount      int
	maxReadyGPUVram uint64
}

type taskPricingKey struct {
	model      modelCalibrationKey
	vramDemand uint64
}

type executionParameters struct {
	sdOverhead    float64
	sdRate        float64
	videoOverhead float64
	videoRate     float64
	llm           llmExecutionParameters
}

const (
	sdFormulaVersion    uint64 = 1
	videoFormulaVersion uint64 = 1
	llmFormulaVersion   uint64 = 2
)

type llmExecutionParameters struct {
	constantSeconds       float64
	secondsPerInputByte   float64
	secondsPerOutputToken float64
	modelSwitchSeconds    float64
	secondsPerImage       float64
	secondsPerMegapixel   float64
}

func (p llmExecutionParameters) values() [6]float64 {
	return [6]float64{
		p.constantSeconds,
		p.secondsPerInputByte,
		p.secondsPerOutputToken,
		p.modelSwitchSeconds,
		p.secondsPerImage,
		p.secondsPerMegapixel,
	}
}

func llmParametersFromValues(values [6]float64) llmExecutionParameters {
	return llmExecutionParameters{
		constantSeconds:       values[0],
		secondsPerInputByte:   values[1],
		secondsPerOutputToken: values[2],
		modelSwitchSeconds:    values[3],
		secondsPerImage:       values[4],
		secondsPerMegapixel:   values[5],
	}
}

type cachedGPUCalibration struct {
	record       models.GPUExecutionCalibration
	dirtyVersion uint64
}

type executionGPUSnapshot struct {
	GPUName    string
	GPUVram    uint64
	CapturedAt time.Time
}

type taskPricingStore struct {
	mu         sync.RWMutex
	records    map[modelCalibrationKey]*modelCalibrationGroup
	aggregates map[taskPricingKey]executionParameters
	snapshots  map[string]executionGPUSnapshot
	version    uint64
}

var globalTaskPricing taskPricingStore

func initialExecutionParameters() executionParameters {
	cfg := config.GetConfig().Task.Pricing.Calibration
	return executionParameters{
		sdOverhead:    cfg.InitialSDOverheadSeconds,
		sdRate:        cfg.InitialSecondsPerSDPixelStep,
		videoOverhead: cfg.InitialVideoOverheadSeconds,
		videoRate:     cfg.InitialSecondsPerVideoUnit,
		llm: llmExecutionParameters{
			constantSeconds:       cfg.InitialLLMConstantSeconds,
			secondsPerInputByte:   cfg.InitialLLMSecondsPerInputByte,
			secondsPerOutputToken: cfg.InitialLLMSecondsPerOutputToken,
			modelSwitchSeconds:    cfg.InitialLLMModelSwitchSeconds,
			secondsPerImage:       cfg.InitialLLMSecondsPerImage,
			secondsPerMegapixel:   cfg.InitialLLMSecondsPerMegapixel,
		},
	}
}

func InitTaskPricing(ctx context.Context, db *gorm.DB) error {
	records, err := models.LoadGPUExecutionCalibrations(ctx, db)
	if err != nil {
		return err
	}
	globalTaskPricing.mu.Lock()
	defer globalTaskPricing.mu.Unlock()
	globalTaskPricing.records = make(map[modelCalibrationKey]*modelCalibrationGroup)
	globalTaskPricing.aggregates = make(map[taskPricingKey]executionParameters)
	globalTaskPricing.snapshots = make(map[string]executionGPUSnapshot)
	globalTaskPricing.version = 0
	for i := range records {
		record := records[i]
		cached := &cachedGPUCalibration{record: record}
		if record.SDFormulaVersion != sdFormulaVersion {
			resetSDCalibration(&cached.record)
			globalTaskPricing.version++
			cached.dirtyVersion = globalTaskPricing.version
		}
		if record.VideoFormulaVersion != videoFormulaVersion {
			resetVideoCalibration(&cached.record)
			globalTaskPricing.version++
			cached.dirtyVersion = globalTaskPricing.version
		}
		if record.LLMFormulaVersion != llmFormulaVersion {
			resetLLMCalibration(&cached.record)
			globalTaskPricing.version++
			cached.dirtyVersion = globalTaskPricing.version
		}
		putCalibrationLocked(keyFromRecord(record), cached)
	}
	publishTaskPricingMetricsLocked()
	return nil
}

// putCalibrationLocked stores the calibration record of key, replacing any
// record of the same key, and refreshes the ready summary of its model group.
func putCalibrationLocked(key gpuCalibrationKey, cached *cachedGPUCalibration) {
	modelKey := key.modelKey()
	group, ok := globalTaskPricing.records[modelKey]
	if !ok {
		group = &modelCalibrationGroup{byGPU: make(map[gpuHardwareKey]*cachedGPUCalibration)}
		globalTaskPricing.records[modelKey] = group
	}
	group.byGPU[key.hardwareKey()] = cached
	refreshGroupReadySummaryLocked(group, key.taskType)
}

func lookupCalibrationLocked(key gpuCalibrationKey) (*cachedGPUCalibration, bool) {
	group, ok := globalTaskPricing.records[key.modelKey()]
	if !ok {
		return nil, false
	}
	cached, ok := group.byGPU[key.hardwareKey()]
	return cached, ok
}

// refreshGroupReadySummaryLocked recomputes the ready summary from the records
// of one model group. It iterates only that group.
func refreshGroupReadySummaryLocked(group *modelCalibrationGroup, taskType models.TaskType) {
	group.readyCount = 0
	group.maxReadyGPUVram = 0
	for hardware, cached := range group.byGPU {
		if !calibrationReady(&cached.record, taskType) {
			continue
		}
		group.readyCount++
		group.maxReadyGPUVram = max(group.maxReadyGPUVram, hardware.vram)
	}
}

// forEachCalibrationLocked visits every calibration record.
func forEachCalibrationLocked(visit func(key gpuCalibrationKey, cached *cachedGPUCalibration)) {
	for modelKey, group := range globalTaskPricing.records {
		for hardware, cached := range group.byGPU {
			visit(gpuCalibrationKey{
				taskType:               modelKey.taskType,
				name:                   hardware.name,
				vram:                   hardware.vram,
				modelName:              modelKey.modelName,
				dtype:                  modelKey.dtype,
				requiredModelFilesHash: modelKey.requiredModelFilesHash,
				quantizationConfigHash: modelKey.quantizationConfigHash,
			}, cached)
		}
	}
}

func keyFromRecord(record models.GPUExecutionCalibration) gpuCalibrationKey {
	return gpuCalibrationKey{
		taskType: record.TaskType, name: record.GPUName, vram: record.GPUVram,
		modelName:              record.ModelName,
		dtype:                  record.DType,
		requiredModelFilesHash: hash32FromColumn(record.RequiredModelFilesHash),
		quantizationConfigHash: hash32FromColumn(record.QuantizationConfigHash),
	}
}

func hash32FromColumn(column []byte) models.Hash32 {
	var hash models.Hash32
	copy(hash[:], column)
	return hash
}

func taskCalibrationKey(task *models.InferenceTask, gpuName string, gpuVram uint64) (gpuCalibrationKey, error) {
	executionHashes, err := task.ExecutionModelFileHashList()
	if err != nil {
		return gpuCalibrationKey{}, err
	}
	return gpuCalibrationKey{
		taskType: task.TaskType, name: gpuName, vram: gpuVram,
		modelName:              task.ModelName,
		dtype:                  task.DType,
		requiredModelFilesHash: models.RequiredModelFilesHash(executionHashes),
		quantizationConfigHash: hash32FromColumn(task.QuantizationConfigHash),
	}, nil
}

func parametersFromRecord(record *models.GPUExecutionCalibration) executionParameters {
	return executionParameters{
		sdOverhead:    record.SDOverheadSeconds,
		sdRate:        record.SecondsPerSDPixelStep,
		videoOverhead: record.VideoOverheadSeconds,
		videoRate:     record.SecondsPerVideoUnit,
		llm: llmExecutionParameters{
			constantSeconds:       record.LLMConstantSeconds,
			secondsPerInputByte:   record.LLMSecondsPerInputByte,
			secondsPerOutputToken: record.LLMSecondsPerOutputToken,
			modelSwitchSeconds:    record.LLMModelSwitchSeconds,
			secondsPerImage:       record.LLMSecondsPerImage,
			secondsPerMegapixel:   record.LLMSecondsPerMegapixel,
		},
	}
}

func resetSDCalibration(record *models.GPUExecutionCalibration) {
	initial := initialExecutionParameters()
	record.SDOverheadSeconds = initial.sdOverhead
	record.SecondsPerSDPixelStep = initial.sdRate
	record.SDFormulaVersion = sdFormulaVersion
	record.SDXTX00, record.SDXTX01, record.SDXTX11 = 0, 0, 0
	record.SDXTY0, record.SDXTY1 = 0, 0
	record.SDSuccessSamples = 0
}

func resetVideoCalibration(record *models.GPUExecutionCalibration) {
	initial := initialExecutionParameters()
	record.VideoOverheadSeconds = initial.videoOverhead
	record.SecondsPerVideoUnit = initial.videoRate
	record.VideoFormulaVersion = videoFormulaVersion
	record.VideoXTX00, record.VideoXTX01, record.VideoXTX11 = 0, 0, 0
	record.VideoXTY0, record.VideoXTY1 = 0, 0
	record.VideoSuccessSamples = 0
}

func resetLLMCalibration(record *models.GPUExecutionCalibration) {
	initial := initialExecutionParameters().llm
	record.LLMConstantSeconds = initial.constantSeconds
	record.LLMSecondsPerInputByte = initial.secondsPerInputByte
	record.LLMSecondsPerOutputToken = initial.secondsPerOutputToken
	record.LLMModelSwitchSeconds = initial.modelSwitchSeconds
	record.LLMSecondsPerImage = initial.secondsPerImage
	record.LLMSecondsPerMegapixel = initial.secondsPerMegapixel
	record.LLMFormulaVersion = llmFormulaVersion
	record.LLMXTX00, record.LLMXTX01, record.LLMXTX02 = 0, 0, 0
	record.LLMXTX03, record.LLMXTX04, record.LLMXTX05 = 0, 0, 0
	record.LLMXTX11, record.LLMXTX12, record.LLMXTX13 = 0, 0, 0
	record.LLMXTX14, record.LLMXTX15, record.LLMXTX22 = 0, 0, 0
	record.LLMXTX23, record.LLMXTX24, record.LLMXTX25 = 0, 0, 0
	record.LLMXTX33, record.LLMXTX34, record.LLMXTX35 = 0, 0, 0
	record.LLMXTX44, record.LLMXTX45, record.LLMXTX55 = 0, 0, 0
	record.LLMXTY0, record.LLMXTY1, record.LLMXTY2 = 0, 0, 0
	record.LLMXTY3, record.LLMXTY4, record.LLMXTY5 = 0, 0, 0
	record.LLMSuccessSamples = 0
}

func taskModelCalibrationKey(task *models.InferenceTask, requiredFilesHash models.Hash32) modelCalibrationKey {
	return modelCalibrationKey{
		taskType:               task.TaskType,
		modelName:              task.ModelName,
		dtype:                  task.DType,
		requiredModelFilesHash: requiredFilesHash,
		quantizationConfigHash: hash32FromColumn(task.QuantizationConfigHash),
	}
}

// exactReadyCalibrationLocked returns the ready record of one GPU for the exact
// model configuration.
func exactReadyCalibrationLocked(modelKey modelCalibrationKey, hardware gpuHardwareKey) (*cachedGPUCalibration, bool) {
	group, ok := globalTaskPricing.records[modelKey]
	if !ok {
		return nil, false
	}
	cached, ok := group.byGPU[hardware]
	if !ok || !calibrationReady(&cached.record, modelKey.taskType) {
		return nil, false
	}
	return cached, true
}

// minVRAMReadyCalibrationsLocked returns the ready records of the exact model
// configuration with GPUVram >= minVRAM. It iterates only that model group.
func minVRAMReadyCalibrationsLocked(modelKey modelCalibrationKey, minVRAM uint64) []*cachedGPUCalibration {
	group, ok := globalTaskPricing.records[modelKey]
	if !ok || group.readyCount == 0 || group.maxReadyGPUVram < minVRAM {
		return nil
	}
	candidates := make([]*cachedGPUCalibration, 0, group.readyCount)
	for hardware, cached := range group.byGPU {
		if hardware.vram >= minVRAM && calibrationReady(&cached.record, modelKey.taskType) {
			candidates = append(candidates, cached)
		}
	}
	return candidates
}

func meanParameters(records []*cachedGPUCalibration, taskType models.TaskType) executionParameters {
	var total executionParameters
	var count float64
	for _, cached := range records {
		parameters := parametersFromRecord(&cached.record)
		if taskType == models.TaskTypeSD {
			total.sdOverhead += parameters.sdOverhead
			total.sdRate += parameters.sdRate
		} else if taskType == models.TaskTypeVideo {
			total.videoOverhead += parameters.videoOverhead
			total.videoRate += parameters.videoRate
		} else {
			totalValues := total.llm.values()
			parameterValues := parameters.llm.values()
			for i := range totalValues {
				totalValues[i] += parameterValues[i]
			}
			total.llm = llmParametersFromValues(totalValues)
		}
		count++
	}
	if count == 0 {
		return initialExecutionParameters()
	}
	if taskType == models.TaskTypeSD {
		total.sdOverhead /= count
		total.sdRate /= count
	} else if taskType == models.TaskTypeVideo {
		total.videoOverhead /= count
		total.videoRate /= count
	} else {
		values := total.llm.values()
		for i := range values {
			values[i] /= count
		}
		total.llm = llmParametersFromValues(values)
	}
	return total
}

func createExactCalibrationLocked(key gpuCalibrationKey) *cachedGPUCalibration {
	initial := initialExecutionParameters()
	cached := &cachedGPUCalibration{record: models.GPUExecutionCalibration{
		TaskType:                 key.taskType,
		GPUName:                  key.name,
		GPUVram:                  key.vram,
		ModelName:                key.modelName,
		DType:                    key.dtype,
		RequiredModelFilesHash:   key.requiredModelFilesHash.Bytes(),
		QuantizationConfigHash:   key.quantizationConfigHash.Bytes(),
		SDOverheadSeconds:        initial.sdOverhead,
		SecondsPerSDPixelStep:    initial.sdRate,
		SDFormulaVersion:         sdFormulaVersion,
		VideoOverheadSeconds:     initial.videoOverhead,
		SecondsPerVideoUnit:      initial.videoRate,
		VideoFormulaVersion:      videoFormulaVersion,
		LLMConstantSeconds:       initial.llm.constantSeconds,
		LLMSecondsPerInputByte:   initial.llm.secondsPerInputByte,
		LLMSecondsPerOutputToken: initial.llm.secondsPerOutputToken,
		LLMModelSwitchSeconds:    initial.llm.modelSwitchSeconds,
		LLMSecondsPerImage:       initial.llm.secondsPerImage,
		LLMSecondsPerMegapixel:   initial.llm.secondsPerMegapixel,
		LLMFormulaVersion:        llmFormulaVersion,
	}}
	putCalibrationLocked(key, cached)
	return cached
}

func exactCalibrationLocked(key gpuCalibrationKey) *cachedGPUCalibration {
	if cached, ok := lookupCalibrationLocked(key); ok {
		return cached
	}
	return createExactCalibrationLocked(key)
}

func getTaskPricingParameters(task *models.InferenceTask) (executionParameters, error) {
	requiredFilesHash, err := task.CalibrationModelFilesHash()
	if err != nil {
		return executionParameters{}, err
	}
	return getTaskPricingParametersWithFilesHash(task, requiredFilesHash), nil
}

// getTaskPricingParametersWithFilesHash uses the exact GPU record for a task
// with RequiredGPU and the min_vram aggregate otherwise. A min_vram aggregate is
// cached only when ready records exist, so configured initial parameters never
// create aggregate cache entries or metric series.
func getTaskPricingParametersWithFilesHash(task *models.InferenceTask, requiredFilesHash models.Hash32) executionParameters {
	modelKey := taskModelCalibrationKey(task, requiredFilesHash)
	if task.RequiredGPU != "" {
		globalTaskPricing.mu.RLock()
		defer globalTaskPricing.mu.RUnlock()
		cached, ok := exactReadyCalibrationLocked(modelKey, gpuHardwareKey{name: task.RequiredGPU, vram: task.RequiredGPUVRAM})
		if !ok {
			return initialExecutionParameters()
		}
		return parametersFromRecord(&cached.record)
	}
	globalTaskPricing.mu.Lock()
	defer globalTaskPricing.mu.Unlock()
	key := taskPricingKey{model: modelKey, vramDemand: task.MinVRAM}
	if parameters, ok := globalTaskPricing.aggregates[key]; ok {
		return parameters
	}
	candidates := minVRAMReadyCalibrationsLocked(modelKey, task.MinVRAM)
	if len(candidates) == 0 {
		return initialExecutionParameters()
	}
	parameters := meanParameters(candidates, task.TaskType)
	globalTaskPricing.aggregates[key] = parameters
	publishTaskPricingMetricsLocked()
	return parameters
}

func CaptureTaskExecutionGPUSnapshot(taskIDCommitment, gpuName string, gpuVram uint64) {
	globalTaskPricing.mu.Lock()
	defer globalTaskPricing.mu.Unlock()
	globalTaskPricing.snapshots[taskIDCommitment] = executionGPUSnapshot{
		GPUName: gpuName, GPUVram: gpuVram, CapturedAt: time.Now(),
	}
}

func DeleteTaskExecutionGPUSnapshot(taskIDCommitment string) {
	globalTaskPricing.mu.Lock()
	defer globalTaskPricing.mu.Unlock()
	delete(globalTaskPricing.snapshots, taskIDCommitment)
}

// DeleteGroupRefundExecutionGPUSnapshots removes execution GPU snapshots for
// TaskEndGroupRefund members after the group can no longer supply verified
// completion tokens for LLM calibration.
func DeleteGroupRefundExecutionGPUSnapshots(ctx context.Context, db *gorm.DB, taskID string) {
	if taskID == "" {
		return
	}
	groupTasks, err := models.GetTaskGroupByTaskID(ctx, db, taskID)
	if err != nil {
		log.Errorf("TaskPricing: failed to load group refund snapshots for cleanup, task_id: %s, error: %v", taskID, err)
		return
	}
	for i := range groupTasks {
		if groupTasks[i].Status == models.TaskEndGroupRefund {
			DeleteTaskExecutionGPUSnapshot(groupTasks[i].TaskIDCommitment)
		}
	}
}

func TaskExecutionGPUSnapshot(taskIDCommitment string) (string, uint64, bool) {
	globalTaskPricing.mu.RLock()
	defer globalTaskPricing.mu.RUnlock()
	snapshot, ok := globalTaskPricing.snapshots[taskIDCommitment]
	return snapshot.GPUName, snapshot.GPUVram, ok
}

func markDirtyLocked(cached *cachedGPUCalibration) {
	globalTaskPricing.version++
	cached.dirtyVersion = globalTaskPricing.version
}

// commitCalibrationLocked stores the updated record of key, marks it dirty,
// refreshes the ready summary of its model group when readiness changed, and
// recomputes the affected min_vram aggregates.
func commitCalibrationLocked(key gpuCalibrationKey, cached *cachedGPUCalibration, next models.GPUExecutionCalibration) {
	wasReady := calibrationReady(&cached.record, key.taskType)
	cached.record = next
	markDirtyLocked(cached)
	if calibrationReady(&cached.record, key.taskType) != wasReady {
		refreshGroupReadySummaryLocked(globalTaskPricing.records[key.modelKey()], key.taskType)
	}
	recomputeAggregatesLocked(key)
}

func recomputeAggregatesLocked(changed gpuCalibrationKey) {
	changedModel := changed.modelKey()
	for key := range globalTaskPricing.aggregates {
		if key.model == changedModel && key.vramDemand <= changed.vram {
			candidates := minVRAMReadyCalibrationsLocked(key.model, key.vramDemand)
			globalTaskPricing.aggregates[key] = meanParameters(candidates, key.model.taskType)
		}
	}
}

func updateVRAMRequirement(record *models.GPUExecutionCalibration, minVRAM uint64) {
	if record.MinVRAMRequirement == 0 || minVRAM < record.MinVRAMRequirement {
		record.MinVRAMRequirement = minVRAM
	}
	if minVRAM > record.MaxVRAMRequirement {
		record.MaxVRAMRequirement = minVRAM
	}
}

func calibrateValidated2DTask(
	task *models.InferenceTask,
	expectedType models.TaskType,
	unitsPtr *uint64,
	updateRecord func(record *models.GPUExecutionCalibration, parameters, initial executionParameters, units, actual float64) error,
) error {
	if task.TaskType != expectedType || unitsPtr == nil || *unitsPtr == 0 ||
		!task.StartTime.Valid || !task.ScoreReadyTime.Valid {
		return nil
	}
	if task.Status != models.TaskValidated && task.Status != models.TaskGroupValidated &&
		task.Status != models.TaskEndGroupRefund {
		return nil
	}
	globalTaskPricing.mu.Lock()
	defer globalTaskPricing.mu.Unlock()
	snapshot, ok := globalTaskPricing.snapshots[task.TaskIDCommitment]
	if !ok {
		return nil
	}
	key, err := taskCalibrationKey(task, snapshot.GPUName, snapshot.GPUVram)
	if err != nil {
		return err
	}
	cached := exactCalibrationLocked(key)
	actual := task.ScoreReadyTime.Time.Sub(task.StartTime.Time).Seconds()
	parameters := parametersFromRecord(&cached.record)
	initial := initialExecutionParameters()
	next := cached.record
	if err := updateRecord(&next, parameters, initial, float64(*unitsPtr), actual); err != nil {
		return err
	}
	updateVRAMRequirement(&next, task.MinVRAM)
	commitCalibrationLocked(key, cached, next)
	publishTaskPricingMetricsLocked()
	return nil
}

func apply2DFitSample(
	xtx00, xtx01, xtx11, xty0, xty1 *float64,
	samples *uint64,
	outOverhead, outRate *float64,
	outVersion *uint64,
	formulaVersion uint64,
	currentOverhead, currentRate, priorOverhead, priorRate, units, actual float64,
) error {
	x := [2]float64{1, units}
	prediction := currentOverhead + x[1]*currentRate
	if prediction > 0 {
		maxActual := prediction * (1 + config.GetConfig().Task.Pricing.Calibration.CalibrationMaxPositiveResidualMultiple)
		if actual > maxActual {
			actual = maxActual
		}
	}
	matrix := mat.NewSymDense(2, nil)
	matrix.SetSym(0, 0, *xtx00)
	matrix.SetSym(0, 1, *xtx01)
	matrix.SetSym(1, 1, *xtx11)
	yValues := [2]float64{*xty0, *xty1}
	accumulateWeightedSample(matrix, yValues[:], x[:], actual, config.GetConfig().Task.Pricing.Calibration.CalibrationAlpha)
	*xtx00, *xtx01, *xtx11 = matrix.At(0, 0), matrix.At(0, 1), matrix.At(1, 1)
	*xty0, *xty1 = yValues[0], yValues[1]
	*samples++

	values, err := fitRidgeLeastSquares(
		matrix,
		yValues[:],
		[]float64{priorOverhead, priorRate},
		config.GetConfig().Task.Pricing.Calibration.CalibrationRegularization,
	)
	if err != nil {
		return err
	}
	*outOverhead = values[0]
	*outRate = values[1]
	*outVersion = formulaVersion
	return nil
}

func CalibrateValidatedSDTask(task *models.InferenceTask) error {
	return calibrateValidated2DTask(
		task,
		models.TaskTypeSD,
		task.SDUnits,
		func(record *models.GPUExecutionCalibration, parameters, initial executionParameters, units, actual float64) error {
			return apply2DFitSample(
				&record.SDXTX00, &record.SDXTX01, &record.SDXTX11,
				&record.SDXTY0, &record.SDXTY1,
				&record.SDSuccessSamples,
				&record.SDOverheadSeconds, &record.SecondsPerSDPixelStep,
				&record.SDFormulaVersion,
				sdFormulaVersion,
				parameters.sdOverhead, parameters.sdRate,
				initial.sdOverhead, initial.sdRate,
				units, actual,
			)
		},
	)
}

func CalibrateValidatedVideoTask(task *models.InferenceTask) error {
	return calibrateValidated2DTask(
		task,
		models.TaskTypeVideo,
		task.VideoUnits,
		func(record *models.GPUExecutionCalibration, parameters, initial executionParameters, units, actual float64) error {
			return apply2DFitSample(
				&record.VideoXTX00, &record.VideoXTX01, &record.VideoXTX11,
				&record.VideoXTY0, &record.VideoXTY1,
				&record.VideoSuccessSamples,
				&record.VideoOverheadSeconds, &record.SecondsPerVideoUnit,
				&record.VideoFormulaVersion,
				videoFormulaVersion,
				parameters.videoOverhead, parameters.videoRate,
				initial.videoOverhead, initial.videoRate,
				units, actual,
			)
		},
	)
}

func llmXTX(record *models.GPUExecutionCalibration) *mat.SymDense {
	matrix := mat.NewSymDense(6, nil)
	matrix.SetSym(0, 0, record.LLMXTX00)
	matrix.SetSym(0, 1, record.LLMXTX01)
	matrix.SetSym(0, 2, record.LLMXTX02)
	matrix.SetSym(0, 3, record.LLMXTX03)
	matrix.SetSym(0, 4, record.LLMXTX04)
	matrix.SetSym(0, 5, record.LLMXTX05)
	matrix.SetSym(1, 1, record.LLMXTX11)
	matrix.SetSym(1, 2, record.LLMXTX12)
	matrix.SetSym(1, 3, record.LLMXTX13)
	matrix.SetSym(1, 4, record.LLMXTX14)
	matrix.SetSym(1, 5, record.LLMXTX15)
	matrix.SetSym(2, 2, record.LLMXTX22)
	matrix.SetSym(2, 3, record.LLMXTX23)
	matrix.SetSym(2, 4, record.LLMXTX24)
	matrix.SetSym(2, 5, record.LLMXTX25)
	matrix.SetSym(3, 3, record.LLMXTX33)
	matrix.SetSym(3, 4, record.LLMXTX34)
	matrix.SetSym(3, 5, record.LLMXTX35)
	matrix.SetSym(4, 4, record.LLMXTX44)
	matrix.SetSym(4, 5, record.LLMXTX45)
	matrix.SetSym(5, 5, record.LLMXTX55)
	return matrix
}

func fitLLMParameters(record *models.GPUExecutionCalibration) error {
	yValues := []float64{
		record.LLMXTY0, record.LLMXTY1, record.LLMXTY2,
		record.LLMXTY3, record.LLMXTY4, record.LLMXTY5,
	}
	initial := initialExecutionParameters().llm.values()
	values, err := fitRidgeLeastSquares(
		llmXTX(record),
		yValues,
		initial[:],
		config.GetConfig().Task.Pricing.Calibration.CalibrationRegularization,
	)
	if err != nil {
		return err
	}
	record.LLMConstantSeconds = values[0]
	record.LLMSecondsPerInputByte = values[1]
	record.LLMSecondsPerOutputToken = values[2]
	record.LLMModelSwitchSeconds = values[3]
	record.LLMSecondsPerImage = values[4]
	record.LLMSecondsPerMegapixel = values[5]
	record.LLMFormulaVersion = llmFormulaVersion
	return nil
}

func CalibrateUploadedLLMTask(task *models.InferenceTask, completionTokens uint64) error {
	if task.TaskType != models.TaskTypeLLM || task.LLMTextInputBytes == nil ||
		task.LLMImageCount == nil || task.LLMImagePixels == nil ||
		!task.StartTime.Valid || !task.ScoreReadyTime.Valid {
		return nil
	}
	if task.Status != models.TaskEndSuccess && task.Status != models.TaskEndGroupSuccess &&
		task.Status != models.TaskEndGroupRefund {
		return nil
	}
	globalTaskPricing.mu.Lock()
	defer globalTaskPricing.mu.Unlock()
	snapshot, ok := globalTaskPricing.snapshots[task.TaskIDCommitment]
	if !ok {
		return nil
	}
	key, err := taskCalibrationKey(task, snapshot.GPUName, snapshot.GPUVram)
	if err != nil {
		return err
	}
	cached := exactCalibrationLocked(key)
	modelSwitched := 0.0
	if task.ModelSwtiched {
		modelSwitched = 1
	}
	x := [6]float64{
		1,
		float64(*task.LLMTextInputBytes),
		float64(completionTokens),
		modelSwitched,
		float64(*task.LLMImageCount),
		float64(*task.LLMImagePixels) / 1_000_000,
	}
	actual := task.ScoreReadyTime.Time.Sub(task.StartTime.Time).Seconds()
	parameterValues := parametersFromRecord(&cached.record).llm.values()
	prediction := 0.0
	for i := range x {
		prediction += x[i] * parameterValues[i]
	}
	if prediction > 0 {
		maxActual := prediction * (1 + config.GetConfig().Task.Pricing.Calibration.CalibrationMaxPositiveResidualMultiple)
		if actual > maxActual {
			actual = maxActual
		}
	}
	next := cached.record
	matrix := llmXTX(&next)
	yValues := [6]float64{
		next.LLMXTY0, next.LLMXTY1, next.LLMXTY2,
		next.LLMXTY3, next.LLMXTY4, next.LLMXTY5,
	}
	accumulateWeightedSample(matrix, yValues[:], x[:], actual, config.GetConfig().Task.Pricing.Calibration.CalibrationAlpha)
	setLLMFitState(&next, matrix, yValues)
	next.LLMSuccessSamples++
	updateVRAMRequirement(&next, task.MinVRAM)
	if err := fitLLMParameters(&next); err != nil {
		return err
	}
	commitCalibrationLocked(key, cached, next)
	publishTaskPricingMetricsLocked()
	return nil
}

func setLLMFitState(record *models.GPUExecutionCalibration, matrix *mat.SymDense, y [6]float64) {
	record.LLMXTX00, record.LLMXTX01, record.LLMXTX02 = matrix.At(0, 0), matrix.At(0, 1), matrix.At(0, 2)
	record.LLMXTX03, record.LLMXTX04, record.LLMXTX05 = matrix.At(0, 3), matrix.At(0, 4), matrix.At(0, 5)
	record.LLMXTX11, record.LLMXTX12 = matrix.At(1, 1), matrix.At(1, 2)
	record.LLMXTX13, record.LLMXTX14, record.LLMXTX15 = matrix.At(1, 3), matrix.At(1, 4), matrix.At(1, 5)
	record.LLMXTX22, record.LLMXTX23 = matrix.At(2, 2), matrix.At(2, 3)
	record.LLMXTX24, record.LLMXTX25 = matrix.At(2, 4), matrix.At(2, 5)
	record.LLMXTX33, record.LLMXTX34, record.LLMXTX35 = matrix.At(3, 3), matrix.At(3, 4), matrix.At(3, 5)
	record.LLMXTX44, record.LLMXTX45, record.LLMXTX55 = matrix.At(4, 4), matrix.At(4, 5), matrix.At(5, 5)
	record.LLMXTY0, record.LLMXTY1, record.LLMXTY2 = y[0], y[1], y[2]
	record.LLMXTY3, record.LLMXTY4, record.LLMXTY5 = y[3], y[4], y[5]
}

func calibrationReady(record *models.GPUExecutionCalibration, taskType models.TaskType) bool {
	warmup := config.GetConfig().Task.Pricing.Calibration.CalibrationWarmupSuccessSamples
	if taskType == models.TaskTypeSD {
		return record.SDSuccessSamples >= warmup && record.SDFormulaVersion == sdFormulaVersion
	}
	if taskType == models.TaskTypeVideo {
		return record.VideoSuccessSamples >= warmup && record.VideoFormulaVersion == videoFormulaVersion
	}
	return record.LLMSuccessSamples >= warmup && record.LLMFormulaVersion == llmFormulaVersion
}

func ComputeExecutionTimeout(task *models.InferenceTask, gpuName string, gpuVram uint64, switched ...bool) (uint64, error) {
	timeoutTask := *task
	if len(switched) > 0 {
		timeoutTask.ModelSwtiched = switched[0]
	}
	description, err := DescribeExecutionTimeout(&timeoutTask, gpuName, gpuVram)
	if err != nil {
		return 0, err
	}
	return description.ComputedTimeout, nil
}

type ExecutionTimeoutDescription struct {
	ColdStart                  bool
	ModelName                  string
	DType                      string
	RequiredModelFilesHash     string
	QuantizationConfigHash     string
	SelectedDType              string
	MinVRAMRequirement         uint64
	MaxVRAMRequirement         uint64
	PredictedExecutionSeconds  float64
	TimeoutMultiplier          float64
	MinExecutionTimeoutSeconds uint64
	MaxExecutionTimeoutSeconds uint64
	ComputedTimeout            uint64
	OverheadSeconds            float64
	ConstantSeconds            float64
	TextInputSeconds           float64
	OutputTokenSeconds         float64
	ModelSwitchSeconds         float64
	ImageCountSeconds          float64
	ImageMegapixelSeconds      float64
}

// DescribeExecutionTimeout returns the cold-start flag, prediction, clamp inputs,
// and computed timeout for normal SD, LLM, and video tasks. Non-relay-owned types
// return the stored Timeout without prediction fields.
func DescribeExecutionTimeout(task *models.InferenceTask, gpuName string, gpuVram uint64) (ExecutionTimeoutDescription, error) {
	execution := config.GetConfig().Task.Timeout.Execution
	requiredFilesHash, err := task.CalibrationModelFilesHash()
	if err != nil {
		return ExecutionTimeoutDescription{}, err
	}
	description := ExecutionTimeoutDescription{
		ModelName:              task.ModelName,
		DType:                  task.DType,
		RequiredModelFilesHash: requiredFilesHash.Hex(),
		QuantizationConfigHash: hash32FromColumn(task.QuantizationConfigHash).Hex(),
		TimeoutMultiplier:      execution.TimeoutMultiplier,
		ComputedTimeout:        task.Timeout,
	}
	if task.TaskType != models.TaskTypeSD && task.TaskType != models.TaskTypeLLM && task.TaskType != models.TaskTypeVideo {
		return description, nil
	}
	minSeconds, maxSeconds, err := ExecutionTimeoutBounds(task.TaskType)
	if err != nil {
		return ExecutionTimeoutDescription{}, err
	}
	description.MinExecutionTimeoutSeconds = minSeconds
	description.MaxExecutionTimeoutSeconds = maxSeconds

	globalTaskPricing.mu.RLock()
	defer globalTaskPricing.mu.RUnlock()
	cached, exactReady := exactReadyCalibrationLocked(
		taskModelCalibrationKey(task, requiredFilesHash),
		gpuHardwareKey{name: gpuName, vram: gpuVram},
	)
	description.ColdStart = !exactReady
	selectedParameters := initialExecutionParameters()
	if exactReady {
		selectedParameters = parametersFromRecord(&cached.record)
		description.SelectedDType = cached.record.DType
		description.MinVRAMRequirement = cached.record.MinVRAMRequirement
		description.MaxVRAMRequirement = cached.record.MaxVRAMRequirement
	}
	prediction, err := computeEstimatedNodeSeconds(task, selectedParameters, task.ModelSwtiched)
	if err != nil {
		return ExecutionTimeoutDescription{}, err
	}
	setSDTimeoutContributions(&description, task, selectedParameters)
	setLLMTimeoutContributions(&description, task, selectedParameters.llm)
	description.PredictedExecutionSeconds = prediction
	timeout := prediction * execution.TimeoutMultiplier
	timeout = math.Max(timeout, float64(minSeconds))
	timeout = math.Min(timeout, float64(maxSeconds))
	description.ComputedTimeout = uint64(math.Ceil(timeout))
	return description, nil
}

// ExecutionTimeoutBounds returns the configured min and max execution Timeout in seconds for an SD, LLM, or video task.
func ExecutionTimeoutBounds(taskType models.TaskType) (uint64, uint64, error) {
	execution := config.GetConfig().Task.Timeout.Execution
	switch taskType {
	case models.TaskTypeSD:
		return execution.SD.MinExecutionTimeoutSeconds, execution.SD.MaxExecutionTimeoutSeconds, nil
	case models.TaskTypeLLM:
		return execution.LLM.MinExecutionTimeoutSeconds, execution.LLM.MaxExecutionTimeoutSeconds, nil
	case models.TaskTypeVideo:
		return execution.Video.MinExecutionTimeoutSeconds, execution.Video.MaxExecutionTimeoutSeconds, nil
	default:
		return 0, 0, fmt.Errorf("execution timeout bounds are not defined for task type %d", taskType)
	}
}

// maxExecutionTimeoutSeconds returns the largest configured max execution Timeout across SD, LLM, and video tasks.
func maxExecutionTimeoutSeconds() uint64 {
	execution := config.GetConfig().Task.Timeout.Execution
	return max(
		execution.SD.MaxExecutionTimeoutSeconds,
		execution.LLM.MaxExecutionTimeoutSeconds,
		execution.Video.MaxExecutionTimeoutSeconds,
	)
}

func setSDTimeoutContributions(description *ExecutionTimeoutDescription, task *models.InferenceTask, parameters executionParameters) {
	if task.TaskType == models.TaskTypeSD {
		description.OverheadSeconds = parameters.sdOverhead
		return
	}
	if task.TaskType == models.TaskTypeVideo {
		description.OverheadSeconds = parameters.videoOverhead
	}
}

func setLLMTimeoutContributions(description *ExecutionTimeoutDescription, task *models.InferenceTask, parameters llmExecutionParameters) {
	if task.TaskType != models.TaskTypeLLM || task.LLMTextInputBytes == nil || task.LLMMaxNewTokens == nil ||
		task.LLMImageCount == nil || task.LLMImagePixels == nil {
		return
	}
	description.ConstantSeconds = parameters.constantSeconds
	description.TextInputSeconds = float64(*task.LLMTextInputBytes) * parameters.secondsPerInputByte
	description.OutputTokenSeconds = float64(*task.LLMMaxNewTokens) * parameters.secondsPerOutputToken
	if task.ModelSwtiched {
		description.ModelSwitchSeconds = parameters.modelSwitchSeconds
	}
	description.ImageCountSeconds = float64(*task.LLMImageCount) * parameters.secondsPerImage
	description.ImageMegapixelSeconds = float64(*task.LLMImagePixels) / 1_000_000 * parameters.secondsPerMegapixel
}

func FlushTaskPricingCalibration(ctx context.Context, db *gorm.DB) error {
	type dirtyRecord struct {
		record  models.GPUExecutionCalibration
		version uint64
	}
	globalTaskPricing.mu.RLock()
	dirty := make([]dirtyRecord, 0)
	forEachCalibrationLocked(func(_ gpuCalibrationKey, cached *cachedGPUCalibration) {
		if cached.dirtyVersion != 0 {
			dirty = append(dirty, dirtyRecord{record: cached.record, version: cached.dirtyVersion})
		}
	})
	globalTaskPricing.mu.RUnlock()
	if len(dirty) == 0 {
		return nil
	}
	// The upsert resolves rows only by the model execution configuration key.
	// Primary keys and timestamps are stripped before the insert, and database
	// IDs are never copied back into the cache: batch-upsert ID reporting is
	// unreliable on MySQL, and a wrong cached ID would make a later flush
	// rewrite an unrelated row through a primary-key conflict.
	records := make([]models.GPUExecutionCalibration, len(dirty))
	for i := range dirty {
		records[i] = dirty[i].record
		records[i].ID = 0
		records[i].CreatedAt = time.Time{}
		records[i].UpdatedAt = time.Time{}
	}
	err := db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "task_type"}, {Name: "gpu_name"}, {Name: "gpu_vram"}, {Name: "model_name"},
			{Name: "dtype"},
			{Name: "required_model_files_hash"}, {Name: "quantization_config_hash"},
		},
		UpdateAll: true,
	}).Create(&records).Error
	if err != nil {
		return err
	}
	globalTaskPricing.mu.Lock()
	defer globalTaskPricing.mu.Unlock()
	for i := range dirty {
		key := keyFromRecord(dirty[i].record)
		if cached, ok := lookupCalibrationLocked(key); ok && cached.dirtyVersion == dirty[i].version {
			cached.dirtyVersion = 0
		}
	}
	return nil
}

func CleanupTaskExecutionGPUSnapshots(now time.Time) int {
	timeouts := config.GetConfig().Task.Timeout
	maxAge := time.Duration(maxExecutionTimeoutSeconds()+
		timeouts.AppValidationTimeoutSeconds+timeouts.ResultUploadTimeoutSeconds) * time.Second
	cutoff := now.Add(-maxAge)
	globalTaskPricing.mu.Lock()
	defer globalTaskPricing.mu.Unlock()
	removed := 0
	for taskID, snapshot := range globalTaskPricing.snapshots {
		if snapshot.CapturedAt.Before(cutoff) {
			delete(globalTaskPricing.snapshots, taskID)
			removed++
		}
	}
	return removed
}

func StartTaskPricingCalibrationFlush(ctx context.Context, db *gorm.DB) {
	interval := time.Duration(config.GetConfig().Task.Pricing.Calibration.CalibrationFlushIntervalSeconds) * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			flushCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if err := FlushTaskPricingCalibration(flushCtx, db); err != nil {
				log.Errorf("TaskPricing: shutdown calibration flush failed: %v", err)
			}
			cancel()
			return
		case now := <-ticker.C:
			if err := FlushTaskPricingCalibration(ctx, db); err != nil && !errors.Is(err, context.Canceled) {
				log.Errorf("TaskPricing: calibration flush failed: %v", err)
			}
			CleanupTaskExecutionGPUSnapshots(now)
		}
	}
}

func publishTaskPricingMetricsLocked() {
	metrics.ResetTaskPricingCalibrationMetrics()
	for key, parameters := range globalTaskPricing.aggregates {
		metrics.SetTaskPricingCalibration(
			metrics.TaskTypeLabel(key.model.taskType), key.model.modelName, key.model.dtype,
			key.model.requiredModelFilesHash.Hex(), key.model.quantizationConfigHash.Hex(), key.vramDemand,
			parameters.sdOverhead, parameters.sdRate,
			parameters.videoOverhead, parameters.videoRate,
			parameters.llm.values(),
		)
	}
	forEachCalibrationLocked(func(key gpuCalibrationKey, cached *cachedGPUCalibration) {
		samples := cached.record.SDSuccessSamples
		if key.taskType == models.TaskTypeLLM {
			samples = cached.record.LLMSuccessSamples
		} else if key.taskType == models.TaskTypeVideo {
			samples = cached.record.VideoSuccessSamples
		}
		metrics.SetGPUExecutionCalibration(
			metrics.TaskTypeLabel(key.taskType),
			key.name,
			key.vram,
			key.modelName,
			key.dtype,
			key.requiredModelFilesHash.Hex(),
			key.quantizationConfigHash.Hex(),
			cached.record.MinVRAMRequirement,
			cached.record.MaxVRAMRequirement,
			cached.record.SDOverheadSeconds,
			cached.record.SecondsPerSDPixelStep,
			cached.record.VideoOverheadSeconds,
			cached.record.SecondsPerVideoUnit,
			parametersFromRecord(&cached.record).llm.values(),
			samples,
		)
	})
}
