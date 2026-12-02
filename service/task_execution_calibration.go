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
	"sync/atomic"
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

// vramRequirement is the MinVRAMRequirement and MaxVRAMRequirement range of a GPU record.
type vramRequirement struct {
	min uint64
	max uint64
}

// modelCalibrationGroup holds the calibration records and min_vram aggregates
// of one model execution configuration.
//
// calibrationMu serializes the samples of the group. metricsMu serializes the
// metric writes of the group and guards publishedVRAM. stateMu guards the
// remaining fields and is held only for short reads and commits. Lock order is
// calibrationMu, metricsMu, stateMu.
type modelCalibrationGroup struct {
	key modelCalibrationKey

	calibrationMu sync.Mutex
	metricsMu     sync.Mutex
	publishedVRAM map[gpuHardwareKey]vramRequirement

	stateMu         sync.RWMutex
	byGPU           map[gpuHardwareKey]*cachedGPUCalibration
	readyCount      int
	maxReadyGPUVram uint64
	aggregates      map[uint64]*minVRAMAggregate
}

// minVRAMAggregate is the equal-weight mean of the ready records of a model
// group whose GPUVram is at least the aggregate VRAMDemand.
type minVRAMAggregate struct {
	readyCount int
	totals     executionParameters
	mean       executionParameters
}

type cachedGPUCalibration struct {
	record       models.GPUExecutionCalibration
	dirtyVersion uint64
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

type executionGPUSnapshot struct {
	GPUName    string
	GPUVram    uint64
	CapturedAt time.Time
}

type taskPricingStore struct {
	groupsMu sync.RWMutex
	groups   map[modelCalibrationKey]*modelCalibrationGroup

	snapshotsMu sync.RWMutex
	snapshots   map[string]executionGPUSnapshot

	dirtyVersion atomic.Uint64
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
	globalTaskPricing.groupsMu.Lock()
	globalTaskPricing.groups = make(map[modelCalibrationKey]*modelCalibrationGroup)
	globalTaskPricing.groupsMu.Unlock()
	globalTaskPricing.snapshotsMu.Lock()
	globalTaskPricing.snapshots = make(map[string]executionGPUSnapshot)
	globalTaskPricing.snapshotsMu.Unlock()
	globalTaskPricing.dirtyVersion.Store(0)
	for i := range records {
		record := records[i]
		cached := &cachedGPUCalibration{record: record}
		if record.SDFormulaVersion != sdFormulaVersion {
			resetSDCalibration(&cached.record)
			cached.dirtyVersion = nextDirtyVersion()
		}
		if record.VideoFormulaVersion != videoFormulaVersion {
			resetVideoCalibration(&cached.record)
			cached.dirtyVersion = nextDirtyVersion()
		}
		if record.LLMFormulaVersion != llmFormulaVersion {
			resetLLMCalibration(&cached.record)
			cached.dirtyVersion = nextDirtyVersion()
		}
		if err := storeCalibration(keyFromRecord(record), cached); err != nil {
			return err
		}
	}
	publishAllTaskPricingMetrics()
	return nil
}

func nextDirtyVersion() uint64 {
	return globalTaskPricing.dirtyVersion.Add(1)
}

// lookupGroup returns the calibration group of the exact model configuration, or nil when none exists.
func lookupGroup(key modelCalibrationKey) *modelCalibrationGroup {
	globalTaskPricing.groupsMu.RLock()
	defer globalTaskPricing.groupsMu.RUnlock()
	return globalTaskPricing.groups[key]
}

func getOrCreateGroup(key modelCalibrationKey) *modelCalibrationGroup {
	if group := lookupGroup(key); group != nil {
		return group
	}
	globalTaskPricing.groupsMu.Lock()
	defer globalTaskPricing.groupsMu.Unlock()
	group, ok := globalTaskPricing.groups[key]
	if !ok {
		group = newModelCalibrationGroup(key)
		globalTaskPricing.groups[key] = group
	}
	return group
}

func calibrationGroups() []*modelCalibrationGroup {
	globalTaskPricing.groupsMu.RLock()
	defer globalTaskPricing.groupsMu.RUnlock()
	groups := make([]*modelCalibrationGroup, 0, len(globalTaskPricing.groups))
	for _, group := range globalTaskPricing.groups {
		groups = append(groups, group)
	}
	return groups
}

func newModelCalibrationGroup(key modelCalibrationKey) *modelCalibrationGroup {
	return &modelCalibrationGroup{
		key:           key,
		publishedVRAM: make(map[gpuHardwareKey]vramRequirement),
		byGPU:         make(map[gpuHardwareKey]*cachedGPUCalibration),
		aggregates:    make(map[uint64]*minVRAMAggregate),
	}
}

// storeCalibration replaces the record of key and updates the aggregates of its
// model group. It does not publish metrics and is used when loading persisted records.
func storeCalibration(key gpuCalibrationKey, cached *cachedGPUCalibration) error {
	group := getOrCreateGroup(key.modelKey())
	group.stateMu.Lock()
	defer group.stateMu.Unlock()
	_, err := group.commitLocked(key.hardwareKey(), cached)
	return err
}

// readyCalibration returns a copy of the ready record of the exact model
// configuration and GPU.
func readyCalibration(modelKey modelCalibrationKey, hardware gpuHardwareKey) (models.GPUExecutionCalibration, bool) {
	group := lookupGroup(modelKey)
	if group == nil {
		return models.GPUExecutionCalibration{}, false
	}
	return group.readyRecord(hardware)
}

// readyRecord returns a copy of the record of hw when it is ready.
func (g *modelCalibrationGroup) readyRecord(hw gpuHardwareKey) (models.GPUExecutionCalibration, bool) {
	g.stateMu.RLock()
	defer g.stateMu.RUnlock()
	cached, ok := g.byGPU[hw]
	if !ok || !calibrationReady(&cached.record, g.key.taskType) {
		return models.GPUExecutionCalibration{}, false
	}
	return cached.record, true
}

// currentRecord returns a copy of the record of key, or a new record with the
// configured initial parameters when none exists.
func (g *modelCalibrationGroup) currentRecord(key gpuCalibrationKey) models.GPUExecutionCalibration {
	g.stateMu.RLock()
	defer g.stateMu.RUnlock()
	if cached, ok := g.byGPU[key.hardwareKey()]; ok {
		return cached.record
	}
	return newCalibrationRecord(key)
}

// updateReadySummaryLocked applies the readiness change of one record to the
// group summary. The caller holds stateMu and has already stored the record.
func (g *modelCalibrationGroup) updateReadySummaryLocked(vram uint64, wasReady, isReady bool) {
	switch {
	case !wasReady && isReady:
		g.readyCount++
		g.maxReadyGPUVram = max(g.maxReadyGPUVram, vram)
	case wasReady && !isReady:
		g.readyCount--
		g.refreshMaxReadyGPUVramLocked()
	}
}

func (g *modelCalibrationGroup) refreshMaxReadyGPUVramLocked() {
	g.maxReadyGPUVram = 0
	for hw, cached := range g.byGPU {
		if calibrationReady(&cached.record, g.key.taskType) {
			g.maxReadyGPUVram = max(g.maxReadyGPUVram, hw.vram)
		}
	}
}

// commitLocked stores cached as the record of hw, applies its readiness change
// to every aggregate with VRAMDemand <= GPUVram, and returns the VRAMDemand
// values of the aggregates whose mean changed. The caller holds stateMu.
func (g *modelCalibrationGroup) commitLocked(hw gpuHardwareKey, cached *cachedGPUCalibration) ([]uint64, error) {
	taskType := g.key.taskType
	previous, existed := g.byGPU[hw]
	wasReady := existed && calibrationReady(&previous.record, taskType)
	isReady := calibrationReady(&cached.record, taskType)
	if !wasReady && !isReady {
		g.byGPU[hw] = cached
		return nil, nil
	}
	if g.readyCount < 0 || (wasReady && g.readyCount == 0) {
		return nil, fmt.Errorf("TaskPricing: group has invalid ready count %d for GPU %s with VRAM %d", g.readyCount, hw.name, hw.vram)
	}
	affected := make([]uint64, 0, len(g.aggregates))
	for vramDemand := range g.aggregates {
		if vramDemand <= hw.vram {
			affected = append(affected, vramDemand)
		}
	}
	for _, vramDemand := range affected {
		aggregate := g.aggregates[vramDemand]
		if aggregate.readyCount < 0 || (wasReady && aggregate.readyCount == 0) {
			return nil, fmt.Errorf("TaskPricing: aggregate min_vram %d has invalid ready count %d for GPU %s with VRAM %d", vramDemand, aggregate.readyCount, hw.name, hw.vram)
		}
	}
	var previousParameters executionParameters
	if wasReady {
		previousParameters = parametersFromRecord(&previous.record)
	}
	nextParameters := parametersFromRecord(&cached.record)
	for _, vramDemand := range affected {
		if err := g.aggregates[vramDemand].applyChange(taskType, wasReady, isReady, previousParameters, nextParameters); err != nil {
			return nil, err
		}
	}
	g.byGPU[hw] = cached
	g.updateReadySummaryLocked(hw.vram, wasReady, isReady)
	return affected, nil
}

// commit stores cached as the record of hw and publishes the changed GPU and
// aggregate metrics. The caller holds calibrationMu when committing a sample.
func (g *modelCalibrationGroup) commit(hw gpuHardwareKey, cached *cachedGPUCalibration) error {
	g.stateMu.Lock()
	affected, err := g.commitLocked(hw, cached)
	g.stateMu.Unlock()
	if err != nil {
		return err
	}
	g.metricsMu.Lock()
	defer g.metricsMu.Unlock()
	g.publishGPURecordLocked(hw)
	g.publishAggregatesLocked(affected)
	return nil
}

// clearDirty marks the record of hw clean when it still has the flushed version.
func (g *modelCalibrationGroup) clearDirty(hw gpuHardwareKey, version uint64) {
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	if cached := g.byGPU[hw]; cached.dirtyVersion == version {
		cached.dirtyVersion = 0
	}
}

// applyChange moves one record's contribution into or out of the aggregate and
// refreshes its mean. The caller holds stateMu.
func (a *minVRAMAggregate) applyChange(taskType models.TaskType, wasReady, isReady bool, previous, next executionParameters) error {
	if a.readyCount < 0 || (wasReady && a.readyCount == 0) {
		return fmt.Errorf("TaskPricing: invalid aggregate ready count %d for wasReady=%t", a.readyCount, wasReady)
	}
	switch {
	case wasReady && isReady:
		delta := addParameters(next, previous, taskType, -1)
		a.totals = addParameters(a.totals, delta, taskType, 1)
	case !wasReady && isReady:
		a.totals = addParameters(a.totals, next, taskType, 1)
		a.readyCount++
	case wasReady && !isReady:
		a.totals = addParameters(a.totals, previous, taskType, -1)
		a.readyCount--
	}
	a.refresh(taskType)
	return nil
}

// refresh recomputes the mean from the totals. Totals are reset when no ready
// record remains, which discards accumulated rounding residue.
func (a *minVRAMAggregate) refresh(taskType models.TaskType) {
	if a.readyCount == 0 {
		a.totals = executionParameters{}
	}
	a.mean = averageParameters(a.totals, a.readyCount, taskType)
}

// newMinVRAMAggregateLocked builds the aggregate for minVRAM from the ready
// records of the group. The caller holds stateMu.
func (g *modelCalibrationGroup) newMinVRAMAggregateLocked(minVRAM uint64) *minVRAMAggregate {
	aggregate := &minVRAMAggregate{}
	for hw, cached := range g.byGPU {
		if hw.vram >= minVRAM && calibrationReady(&cached.record, g.key.taskType) {
			aggregate.totals = addParameters(aggregate.totals, parametersFromRecord(&cached.record), g.key.taskType, 1)
			aggregate.readyCount++
		}
	}
	aggregate.refresh(g.key.taskType)
	return aggregate
}

// addParameters adds sign times the coefficients of taskType in parameters to total.
func addParameters(total, parameters executionParameters, taskType models.TaskType, sign float64) executionParameters {
	switch taskType {
	case models.TaskTypeSD:
		total.sdOverhead += sign * parameters.sdOverhead
		total.sdRate += sign * parameters.sdRate
	case models.TaskTypeVideo:
		total.videoOverhead += sign * parameters.videoOverhead
		total.videoRate += sign * parameters.videoRate
	default:
		values := total.llm.values()
		parameterValues := parameters.llm.values()
		for i := range values {
			values[i] += sign * parameterValues[i]
		}
		total.llm = llmParametersFromValues(values)
	}
	return total
}

// averageParameters returns the equal-weight mean of the summed coefficients of
// count records, or the configured initial parameters when count is zero.
func averageParameters(total executionParameters, count int, taskType models.TaskType) executionParameters {
	if count == 0 {
		return initialExecutionParameters()
	}
	divisor := float64(count)
	switch taskType {
	case models.TaskTypeSD:
		total.sdOverhead /= divisor
		total.sdRate /= divisor
	case models.TaskTypeVideo:
		total.videoOverhead /= divisor
		total.videoRate /= divisor
	default:
		values := total.llm.values()
		for i := range values {
			values[i] /= divisor
		}
		total.llm = llmParametersFromValues(values)
	}
	return total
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

// taskCalibrationTarget returns the exact calibration key of the GPU that
// executed task. The boolean is false when no execution GPU snapshot exists.
func taskCalibrationTarget(task *models.InferenceTask) (gpuCalibrationKey, bool, error) {
	gpuName, gpuVram, ok := TaskExecutionGPUSnapshot(task.TaskIDCommitment)
	if !ok {
		return gpuCalibrationKey{}, false, nil
	}
	key, err := taskCalibrationKey(task, gpuName, gpuVram)
	if err != nil {
		return gpuCalibrationKey{}, false, err
	}
	return key, true, nil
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

func getTaskPricingParameters(task *models.InferenceTask) (executionParameters, error) {
	requiredFilesHash, err := task.CalibrationModelFilesHash()
	if err != nil {
		return executionParameters{}, err
	}
	return getTaskPricingParametersWithFilesHash(task, requiredFilesHash), nil
}

// getTaskPricingParametersWithFilesHash uses the exact GPU record for a task
// with RequiredGPU and the min_vram aggregate otherwise.
func getTaskPricingParametersWithFilesHash(task *models.InferenceTask, requiredFilesHash models.Hash32) executionParameters {
	group := lookupGroup(taskModelCalibrationKey(task, requiredFilesHash))
	if group == nil {
		return initialExecutionParameters()
	}
	if task.RequiredGPU != "" {
		record, ok := group.readyRecord(gpuHardwareKey{name: task.RequiredGPU, vram: task.RequiredGPUVRAM})
		if !ok {
			return initialExecutionParameters()
		}
		return parametersFromRecord(&record)
	}
	return group.minVRAMParameters(task.MinVRAM)
}

// minVRAMParameters returns the aggregate for minVRAM. The aggregate is created
// on first use when at least one ready record qualifies.
func (g *modelCalibrationGroup) minVRAMParameters(minVRAM uint64) executionParameters {
	g.stateMu.RLock()
	if aggregate, ok := g.aggregates[minVRAM]; ok {
		mean := aggregate.mean
		g.stateMu.RUnlock()
		return mean
	}
	noReadyCandidate := g.readyCount == 0 || g.maxReadyGPUVram < minVRAM
	g.stateMu.RUnlock()
	if noReadyCandidate {
		return initialExecutionParameters()
	}
	return g.createMinVRAMAggregate(minVRAM)
}

func (g *modelCalibrationGroup) createMinVRAMAggregate(minVRAM uint64) executionParameters {
	g.stateMu.Lock()
	if aggregate, ok := g.aggregates[minVRAM]; ok {
		mean := aggregate.mean
		g.stateMu.Unlock()
		return mean
	}
	if g.readyCount == 0 || g.maxReadyGPUVram < minVRAM {
		g.stateMu.Unlock()
		return initialExecutionParameters()
	}
	aggregate := g.newMinVRAMAggregateLocked(minVRAM)
	g.aggregates[minVRAM] = aggregate
	mean := aggregate.mean
	g.stateMu.Unlock()

	g.metricsMu.Lock()
	defer g.metricsMu.Unlock()
	g.publishAggregatesLocked([]uint64{minVRAM})
	return mean
}

func CaptureTaskExecutionGPUSnapshot(taskIDCommitment, gpuName string, gpuVram uint64) {
	globalTaskPricing.snapshotsMu.Lock()
	defer globalTaskPricing.snapshotsMu.Unlock()
	globalTaskPricing.snapshots[taskIDCommitment] = executionGPUSnapshot{
		GPUName: gpuName, GPUVram: gpuVram, CapturedAt: time.Now(),
	}
}

func DeleteTaskExecutionGPUSnapshot(taskIDCommitment string) {
	globalTaskPricing.snapshotsMu.Lock()
	defer globalTaskPricing.snapshotsMu.Unlock()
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
	globalTaskPricing.snapshotsMu.RLock()
	defer globalTaskPricing.snapshotsMu.RUnlock()
	snapshot, ok := globalTaskPricing.snapshots[taskIDCommitment]
	return snapshot.GPUName, snapshot.GPUVram, ok
}

func updateVRAMRequirement(record *models.GPUExecutionCalibration, minVRAM uint64) {
	if record.MinVRAMRequirement == 0 || minVRAM < record.MinVRAMRequirement {
		record.MinVRAMRequirement = minVRAM
	}
	if minVRAM > record.MaxVRAMRequirement {
		record.MaxVRAMRequirement = minVRAM
	}
}

// commitCalibration fits one sample into a copy of the record of key and
// commits the result. The group calibration lock keeps concurrent samples of
// the same model configuration from overwriting each other's fit.
func commitCalibration(key gpuCalibrationKey, task *models.InferenceTask, fit func(record *models.GPUExecutionCalibration) error) error {
	group := getOrCreateGroup(key.modelKey())
	group.calibrationMu.Lock()
	defer group.calibrationMu.Unlock()
	next := group.currentRecord(key)
	if err := fit(&next); err != nil {
		return err
	}
	updateVRAMRequirement(&next, task.MinVRAM)
	return group.commit(key.hardwareKey(), &cachedGPUCalibration{record: next, dirtyVersion: nextDirtyVersion()})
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
	key, ok, err := taskCalibrationTarget(task)
	if err != nil || !ok {
		return err
	}
	units := float64(*unitsPtr)
	actual := task.ScoreReadyTime.Time.Sub(task.StartTime.Time).Seconds()
	return commitCalibration(key, task, func(record *models.GPUExecutionCalibration) error {
		return updateRecord(record, parametersFromRecord(record), initialExecutionParameters(), units, actual)
	})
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
	key, ok, err := taskCalibrationTarget(task)
	if err != nil || !ok {
		return err
	}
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
	return commitCalibration(key, task, func(next *models.GPUExecutionCalibration) error {
		parameterValues := parametersFromRecord(next).llm.values()
		prediction := 0.0
		for i := range x {
			prediction += x[i] * parameterValues[i]
		}
		sample := actual
		if prediction > 0 {
			maxActual := prediction * (1 + config.GetConfig().Task.Pricing.Calibration.CalibrationMaxPositiveResidualMultiple)
			if sample > maxActual {
				sample = maxActual
			}
		}
		matrix := llmXTX(next)
		yValues := [6]float64{
			next.LLMXTY0, next.LLMXTY1, next.LLMXTY2,
			next.LLMXTY3, next.LLMXTY4, next.LLMXTY5,
		}
		accumulateWeightedSample(matrix, yValues[:], x[:], sample, config.GetConfig().Task.Pricing.Calibration.CalibrationAlpha)
		setLLMFitState(next, matrix, yValues)
		next.LLMSuccessSamples++
		return fitLLMParameters(next)
	})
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

	record, exactReady := readyCalibration(
		taskModelCalibrationKey(task, requiredFilesHash),
		gpuHardwareKey{name: gpuName, vram: gpuVram},
	)
	description.ColdStart = !exactReady
	selectedParameters := initialExecutionParameters()
	if exactReady {
		selectedParameters = parametersFromRecord(&record)
		description.SelectedDType = record.DType
		description.MinVRAMRequirement = record.MinVRAMRequirement
		description.MaxVRAMRequirement = record.MaxVRAMRequirement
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
		group   *modelCalibrationGroup
		hw      gpuHardwareKey
		record  models.GPUExecutionCalibration
		version uint64
	}
	dirty := make([]dirtyRecord, 0)
	for _, group := range calibrationGroups() {
		group.stateMu.RLock()
		for hw, cached := range group.byGPU {
			if cached.dirtyVersion != 0 {
				dirty = append(dirty, dirtyRecord{group: group, hw: hw, record: cached.record, version: cached.dirtyVersion})
			}
		}
		group.stateMu.RUnlock()
	}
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
	for i := range dirty {
		dirty[i].group.clearDirty(dirty[i].hw, dirty[i].version)
	}
	return nil
}

func CleanupTaskExecutionGPUSnapshots(now time.Time) int {
	timeouts := config.GetConfig().Task.Timeout
	maxAge := time.Duration(maxExecutionTimeoutSeconds()+
		timeouts.AppValidationTimeoutSeconds+timeouts.ResultUploadTimeoutSeconds) * time.Second
	cutoff := now.Add(-maxAge)
	globalTaskPricing.snapshotsMu.Lock()
	defer globalTaskPricing.snapshotsMu.Unlock()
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

// publishAllTaskPricingMetrics rebuilds every calibration metric series. It is
// used only during startup, before any calibration can run.
func publishAllTaskPricingMetrics() {
	metrics.ResetTaskPricingCalibrationMetrics()
	for _, group := range calibrationGroups() {
		group.metricsMu.Lock()
		group.stateMu.RLock()
		hardware := make([]gpuHardwareKey, 0, len(group.byGPU))
		for hw := range group.byGPU {
			hardware = append(hardware, hw)
		}
		vramDemands := make([]uint64, 0, len(group.aggregates))
		for vramDemand := range group.aggregates {
			vramDemands = append(vramDemands, vramDemand)
		}
		group.stateMu.RUnlock()
		for _, hw := range hardware {
			group.publishGPURecordLocked(hw)
		}
		group.publishAggregatesLocked(vramDemands)
		group.metricsMu.Unlock()
	}
}

// publishGPURecordLocked writes the GPU record of hw with its current state and
// removes the series of its previous VRAM range when that range changed. The
// caller holds metricsMu.
func (g *modelCalibrationGroup) publishGPURecordLocked(hw gpuHardwareKey) {
	g.stateMu.RLock()
	record := g.byGPU[hw].record
	g.stateMu.RUnlock()

	requirement := vramRequirement{min: record.MinVRAMRequirement, max: record.MaxVRAMRequirement}
	taskType := metrics.TaskTypeLabel(g.key.taskType)
	requiredModelFilesHash := g.key.requiredModelFilesHash.Hex()
	quantizationConfigHash := g.key.quantizationConfigHash.Hex()
	if previous, ok := g.publishedVRAM[hw]; ok && previous != requirement {
		metrics.DeleteGPUExecutionCalibration(
			taskType, hw.name, hw.vram, g.key.modelName, g.key.dtype,
			requiredModelFilesHash, quantizationConfigHash, previous.min, previous.max,
		)
	}
	metrics.SetGPUExecutionCalibration(
		taskType, hw.name, hw.vram, g.key.modelName, g.key.dtype,
		requiredModelFilesHash, quantizationConfigHash, requirement.min, requirement.max,
		record.SDOverheadSeconds, record.SecondsPerSDPixelStep,
		record.VideoOverheadSeconds, record.SecondsPerVideoUnit,
		parametersFromRecord(&record).llm.values(),
		calibrationSampleCount(&record, g.key.taskType),
	)
	g.publishedVRAM[hw] = requirement
}

// publishAggregatesLocked writes the current mean of each listed aggregate. The
// caller holds metricsMu.
func (g *modelCalibrationGroup) publishAggregatesLocked(vramDemands []uint64) {
	if len(vramDemands) == 0 {
		return
	}
	g.stateMu.RLock()
	means := make([]executionParameters, len(vramDemands))
	for i, vramDemand := range vramDemands {
		means[i] = g.aggregates[vramDemand].mean
	}
	g.stateMu.RUnlock()

	taskType := metrics.TaskTypeLabel(g.key.taskType)
	requiredModelFilesHash := g.key.requiredModelFilesHash.Hex()
	quantizationConfigHash := g.key.quantizationConfigHash.Hex()
	for i, vramDemand := range vramDemands {
		parameters := means[i]
		metrics.SetTaskPricingCalibration(
			taskType, g.key.modelName, g.key.dtype, requiredModelFilesHash, quantizationConfigHash, vramDemand,
			parameters.sdOverhead, parameters.sdRate,
			parameters.videoOverhead, parameters.videoRate,
			parameters.llm.values(),
		)
	}
}

// calibrationSampleCount returns the cumulative successful-sample count of the task type.
func calibrationSampleCount(record *models.GPUExecutionCalibration, taskType models.TaskType) uint64 {
	switch taskType {
	case models.TaskTypeLLM:
		return record.LLMSuccessSamples
	case models.TaskTypeVideo:
		return record.VideoSuccessSamples
	default:
		return record.SDSuccessSamples
	}
}

// newCalibrationRecord returns a record for key with the configured initial parameters and no samples.
func newCalibrationRecord(key gpuCalibrationKey) models.GPUExecutionCalibration {
	initial := initialExecutionParameters()
	return models.GPUExecutionCalibration{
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
	}
}
