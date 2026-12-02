package models

import (
	"context"
	"crynux_relay/api/v2/response"
	"crynux_relay/config"
	dbmodels "crynux_relay/models"
	"crynux_relay/service"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
)

func uint64Ptr(v uint64) *uint64 { return &v }

func strPtr(v string) *string { return &v }

func testExecutionTimeContext() *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v2/models/sd/execution-time", nil)
	return c
}

func requireValidationError(t *testing.T, err error, field string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected validation error")
	}
	validation, ok := err.(*response.ValidationErrorResponse)
	if !ok {
		t.Fatalf("expected ValidationErrorResponse, got %T: %v", err, err)
	}
	if validation.GetFieldName() != field {
		t.Fatalf("expected field %q, got %q", field, validation.GetFieldName())
	}
}

func initExecutionTimeAPITest(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	content := "environment: test\n" +
		"db:\n" +
		"  driver: sqlite\n" +
		"  connection: ':memory:'\n" +
		"  log:\n" +
		"    level: info\n" +
		"    output: stdout\n" +
		"blockchains: {}\n" +
		"http:\n" +
		"  max_body_bytes: 33554432\n" +
		"stats:\n" +
		"  init_start_time: \"2026-01-01T00:00:00Z\"\n" +
		"network_flops:\n" +
		"  gpu_flops_file: \"config/gpu_flops.json\"\n" +
		"task:\n" +
		"  result_max_uncompressed_bytes: 1073741824\n" +
		"  validation:\n" +
		"    video_distance_mean_threshold: 10\n" +
		"    video_distance_max_threshold: 20\n" +
		"    video_audio_distance_threshold: 16\n" +
		"    video_upload_audio_distance_threshold: 2\n" +
		"    passive_slash_mode: true\n" +
		"  history:\n" +
		"    history_cleanup_batch_size: 2000\n" +
		"  batch:\n" +
		"    batch_create_max_items: 100\n" +
		"    batch_status_max_items: 500\n" +
		"    batch_validate_max_items: 100\n" +
		"    batch_abort_max_items: 100\n" +
		"  matching:\n" +
		"    batch_size: 100\n" +
		"    tick_interval_seconds: 2\n" +
		"  schema:\n" +
		"    stable_diffusion_inference: \"https://raw.githubusercontent.com/crynux-network/stable-diffusion-task/main/schema/image-task.json\"\n" +
		"    gpt_inference: \"https://raw.githubusercontent.com/crynux-network/gpt-task/main/schema/gpt-inference-task.json\"\n" +
		"    stable_diffusion_finetune_lora: \"https://raw.githubusercontent.com/crynux-network/stable-diffusion-task/main/schema/stable-diffusion-finetune-lora-task.json\"\n" +
		"    video_inference: \"https://raw.githubusercontent.com/crynux-network/stable-diffusion-task/main/schema/video-task.json\"\n" +
		"  pricing:\n" +
		"    base_vram: 8\n" +
		"    default_llm_max_new_tokens: 256\n" +
		"    queued_task_priority_snapshot_interval_seconds: 300\n" +
		"    calibration:\n" +
		"      initial_sd_overhead_seconds: 30\n" +
		"      initial_seconds_per_sd_pixel_step: 0.00003814697265625\n" +
		"      initial_video_overhead_seconds: 30\n" +
		"      initial_seconds_per_video_unit: 0.000001\n" +
		"      initial_llm_constant_seconds: 30\n" +
		"      initial_llm_seconds_per_input_byte: 0.0001\n" +
		"      initial_llm_seconds_per_output_token: 0.1\n" +
		"      initial_llm_model_switch_seconds: 120\n" +
		"      initial_llm_seconds_per_image: 10\n" +
		"      initial_llm_seconds_per_megapixel: 5\n" +
		"      calibration_alpha: 0.1\n" +
		"      calibration_regularization: 0.000000001\n" +
		"      calibration_max_positive_residual_multiple: 3\n" +
		"      calibration_warmup_success_samples: 10\n" +
		"      calibration_flush_interval_seconds: 3600\n" +
		"  timeout:\n" +
		"    default_queue_timeout_seconds: 21600\n" +
		"    max_queue_timeout_seconds: 259200\n" +
		"    app_validation_timeout_seconds: 600\n" +
		"    result_upload_timeout_seconds: 600\n" +
		"    scan_batch_size: 100\n" +
		"    execution:\n" +
		"      timeout_multiplier: 2\n" +
		"      sd:\n" +
		"        min_execution_timeout_seconds: 60\n" +
		"        max_execution_timeout_seconds: 7200\n" +
		"      llm:\n" +
		"        min_execution_timeout_seconds: 60\n" +
		"        max_execution_timeout_seconds: 7200\n" +
		"      video:\n" +
		"        min_execution_timeout_seconds: 60\n" +
		"        max_execution_timeout_seconds: 7200\n" +
		"staking_score:\n" +
		"  locked_emission_coefficient: 1.0\n" +
		"model_distribution:\n" +
		"  controller_interval_seconds: 60\n" +
		"  demand_window_seconds: 1800\n" +
		"  safety_factor: 2.0\n" +
		"  min_nodes: 1\n" +
		"  max_nodes: 10\n" +
		"  download_timeout_seconds: 1800\n" +
		"huggingface:\n" +
		"  api_base_url: \"https://huggingface.co\"\n" +
		"  timeout_seconds: 5\n" +
		"  cache_ttl_seconds: 300\n" +
		"qos:\n" +
		"  tracing_max_task_events: 50\n" +
		"  penalty_factor: 0.3\n" +
		"  first_timeout_penalty_factor: 0.95\n" +
		"  first_timeout_health_threshold: 0.99\n" +
		"  success_boost: 0.15\n" +
		"  recovery_tau_minutes: 30\n" +
		"  health_exclude_enter_threshold: 0.2\n" +
		"  health_exclude_exit_threshold: 0.8\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(content), 0o644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}
	if err := config.InitConfig(dir); err != nil {
		t.Fatalf("failed to init config: %v", err)
	}
	if err := config.InitDB(config.GetConfig()); err != nil {
		t.Fatalf("failed to init db: %v", err)
	}
	if err := config.GetDB().AutoMigrate(
		&dbmodels.Node{},
		&dbmodels.ModelFile{},
		&dbmodels.NodeModel{},
		&dbmodels.NodeInMemoryModel{},
		&dbmodels.GPUExecutionCalibration{},
	); err != nil {
		t.Fatalf("failed to migrate models: %v", err)
	}
	if err := service.InitTaskPricing(context.Background(), config.GetDB()); err != nil {
		t.Fatalf("failed to init task pricing: %v", err)
	}
}

func nullQuantizationHashBytes(t *testing.T) []byte {
	t.Helper()
	h, err := dbmodels.QuantizationConfigHash(nil)
	if err != nil {
		t.Fatalf("null quantization hash: %v", err)
	}
	return h.Bytes()
}

func computeRequiredFilesHash(t *testing.T, entries []dbmodels.ModelFileEntry) dbmodels.Hash32 {
	t.Helper()
	hashes := make([]dbmodels.Hash32, 0, len(entries))
	for _, entry := range entries {
		h, err := entry.Normalized().ModelFileHash()
		if err != nil {
			t.Fatalf("entry hash: %v", err)
		}
		hashes = append(hashes, h)
	}
	return dbmodels.RequiredModelFilesHash(hashes)
}

func seedOnlineNodeModelEntry(t *testing.T, nodeAddress string, entry dbmodels.ModelFileEntry) {
	t.Helper()
	db := config.GetDB()
	node := dbmodels.Node{
		Address: nodeAddress,
		Status:  dbmodels.NodeStatusAvailable,
		GPUName: "A100",
		GPUVram: 40,
	}
	if err := db.Where("address = ?", nodeAddress).FirstOrCreate(&node).Error; err != nil {
		t.Fatalf("seed node: %v", err)
	}
	catalogRow, err := dbmodels.NewModelFile(entry)
	if err != nil {
		t.Fatalf("new model file: %v", err)
	}
	if err := dbmodels.UpsertModelFiles(context.Background(), db, []dbmodels.ModelFile{*catalogRow}); err != nil {
		t.Fatalf("upsert model file: %v", err)
	}
	nodeModel := dbmodels.NodeModel{
		NodeAddress:   nodeAddress,
		ModelFileHash: catalogRow.ModelFileHash,
	}
	if err := db.Create(&nodeModel).Error; err != nil {
		t.Fatalf("seed node model: %v", err)
	}
}

func seedCatalogModelEntry(t *testing.T, entry dbmodels.ModelFileEntry) {
	t.Helper()
	catalogRow, err := dbmodels.NewModelFile(entry)
	if err != nil {
		t.Fatalf("new model file: %v", err)
	}
	if err := dbmodels.UpsertModelFiles(context.Background(), config.GetDB(), []dbmodels.ModelFile{*catalogRow}); err != nil {
		t.Fatalf("upsert model file: %v", err)
	}
}

func seedSDCalibrations(t *testing.T, rows []dbmodels.GPUExecutionCalibration) {
	t.Helper()
	if err := config.GetDB().Create(&rows).Error; err != nil {
		t.Fatalf("seed calibrations: %v", err)
	}
	if err := service.InitTaskPricing(context.Background(), config.GetDB()); err != nil {
		t.Fatalf("reload task pricing: %v", err)
	}
}

func readySDCalibration(t *testing.T, model string, filesHash dbmodels.Hash32, gpuName string, overhead, rate float64) dbmodels.GPUExecutionCalibration {
	t.Helper()
	return dbmodels.GPUExecutionCalibration{
		TaskType: dbmodels.TaskTypeSD, GPUName: gpuName, GPUVram: 40,
		ModelName: model, DType: "float16",
		RequiredModelFilesHash: filesHash.Bytes(), QuantizationConfigHash: nullQuantizationHashBytes(t),
		SDOverheadSeconds: overhead, SDFormulaVersion: 1, SecondsPerSDPixelStep: rate, SDSuccessSamples: 10,
		LLMFormulaVersion: 2,
	}
}

func requireInitialSDExecutionTime(t *testing.T, data SDExecutionTimeData) {
	t.Helper()
	cfg := config.GetConfig().Task.Pricing.Calibration
	if data.OverheadSeconds != cfg.InitialSDOverheadSeconds || data.SecondsPerSDPixelStep != cfg.InitialSecondsPerSDPixelStep {
		t.Fatalf("expected initial coefficients, got %+v", data)
	}
}

func getSDExecutionTimeOrFail(t *testing.T, in *GetSDExecutionTimeInput) SDExecutionTimeData {
	t.Helper()
	resp, err := GetSDExecutionTime(testExecutionTimeContext(), in)
	if err != nil {
		t.Fatalf("GetSDExecutionTime failed: %v", err)
	}
	return resp.Data
}

func TestGetSDExecutionTimeOfflineHolderReturnsInitial(t *testing.T) {
	initExecutionTimeAPITest(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	entry := dbmodels.ModelFileEntry{
		SourceType: dbmodels.ModelSourceTypeHuggingFace,
		Format:     dbmodels.ImageBaseModelFormat,
		Repository: model,
		Revision:   "1111111111111111111111111111111111111111",
	}
	nodeAddress := "0x0000000000000000000000000000000000000003"
	seedOnlineNodeModelEntry(t, nodeAddress, entry)
	if err := config.GetDB().Model(&dbmodels.Node{}).Where("address = ?", nodeAddress).
		Update("status", dbmodels.NodeStatusPaused).Error; err != nil {
		t.Fatalf("pause node: %v", err)
	}
	filesHash := computeRequiredFilesHash(t, []dbmodels.ModelFileEntry{entry})
	seedSDCalibrations(t, []dbmodels.GPUExecutionCalibration{
		readySDCalibration(t, model, filesHash, "A100", 42, 0.0001),
	})

	data := getSDExecutionTimeOrFail(t, &GetSDExecutionTimeInput{
		Model: model, MinVRAM: uint64Ptr(24), Dtype: strPtr("float16"),
	})
	requireInitialSDExecutionTime(t, data)
}

func TestGetSDExecutionTimeCatalogOnlyRevisionsReturnInitial(t *testing.T) {
	initExecutionTimeAPITest(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	older := dbmodels.ModelFileEntry{
		SourceType: dbmodels.ModelSourceTypeHuggingFace,
		Format:     dbmodels.ImageBaseModelFormat,
		Repository: model,
		Revision:   "2222222222222222222222222222222222222222",
	}
	newer := older
	newer.Revision = "3333333333333333333333333333333333333333"
	seedCatalogModelEntry(t, older)
	seedCatalogModelEntry(t, newer)
	seedSDCalibrations(t, []dbmodels.GPUExecutionCalibration{
		readySDCalibration(t, model, computeRequiredFilesHash(t, []dbmodels.ModelFileEntry{older}), "A100", 10, 0.0001),
		readySDCalibration(t, model, computeRequiredFilesHash(t, []dbmodels.ModelFileEntry{newer}), "A100", 20, 0.0002),
	})

	data := getSDExecutionTimeOrFail(t, &GetSDExecutionTimeInput{
		Model: model, MinVRAM: uint64Ptr(24), Dtype: strPtr("float16"),
	})
	requireInitialSDExecutionTime(t, data)
}

func TestGetSDExecutionTimeUnresolvedComponentReturnsInitial(t *testing.T) {
	initExecutionTimeAPITest(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	base := dbmodels.ModelFileEntry{
		SourceType: dbmodels.ModelSourceTypeHuggingFace,
		Format:     dbmodels.ImageBaseModelFormat,
		Repository: model,
		Revision:   "5555555555555555555555555555555555555555",
	}
	vae := dbmodels.ModelFileEntry{
		SourceType: dbmodels.ModelSourceTypeHuggingFace,
		Format:     "diffusers",
		Repository: "madebyollin/sdxl-vae-fp16-fix",
		Revision:   "6666666666666666666666666666666666666666",
	}
	seedOnlineNodeModelEntry(t, "0x0000000000000000000000000000000000000004", base)
	seedCatalogModelEntry(t, vae)
	seedSDCalibrations(t, []dbmodels.GPUExecutionCalibration{
		readySDCalibration(t, model, computeRequiredFilesHash(t, []dbmodels.ModelFileEntry{base}), "A100", 15, 0.0001),
		readySDCalibration(t, model, computeRequiredFilesHash(t, []dbmodels.ModelFileEntry{base, vae}), "A100", 25, 0.0002),
	})

	baseOnly := getSDExecutionTimeOrFail(t, &GetSDExecutionTimeInput{
		Model: model, MinVRAM: uint64Ptr(24), Dtype: strPtr("float16"),
	})
	if baseOnly.OverheadSeconds != 15 || baseOnly.SecondsPerSDPixelStep != 0.0001 {
		t.Fatalf("expected base-only coefficients, got %+v", baseOnly)
	}
	withVAE := getSDExecutionTimeOrFail(t, &GetSDExecutionTimeInput{
		Model:      model,
		Components: strPtr(`{"vae":{"format":"diffusers","repo":"madebyollin/sdxl-vae-fp16-fix"}}`),
		MinVRAM:    uint64Ptr(24),
		Dtype:      strPtr("float16"),
	})
	requireInitialSDExecutionTime(t, withVAE)
}

func TestGetSDExecutionTimeMissingModel(t *testing.T) {
	_, err := GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{MinVRAM: uint64Ptr(24)})
	requireValidationError(t, err, "model")
}

func TestGetSDExecutionTimeMissingDtype(t *testing.T) {
	_, err := GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{
		Model:   "stabilityai/stable-diffusion-xl-base-1.0",
		MinVRAM: uint64Ptr(24),
	})
	requireValidationError(t, err, "dtype")
}

func TestGetSDExecutionTimeBothSelectionModes(t *testing.T) {
	_, err := GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{
		Model:   "stabilityai/stable-diffusion-xl-base-1.0",
		MinVRAM: uint64Ptr(24),
		GPUName: strPtr("NVIDIA GeForce RTX 4090"),
		GPUVRAM: uint64Ptr(24),
	})
	requireValidationError(t, err, "min_vram")
}

func TestGetSDExecutionTimeOnlyGPUName(t *testing.T) {
	_, err := GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{
		Model:   "stabilityai/stable-diffusion-xl-base-1.0",
		GPUName: strPtr("NVIDIA GeForce RTX 4090"),
	})
	requireValidationError(t, err, "gpu_vram")
}

func TestGetSDExecutionTimeMinVRAMZero(t *testing.T) {
	_, err := GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{
		Model:   "stabilityai/stable-diffusion-xl-base-1.0",
		MinVRAM: uint64Ptr(0),
	})
	requireValidationError(t, err, "min_vram")
}

func TestGetExecutionTimeInvalidRevisionAndComponents(t *testing.T) {
	initExecutionTimeAPITest(t)

	_, err := GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{
		Model:    "stabilityai/stable-diffusion-xl-base-1.0",
		Revision: strPtr("main"),
		MinVRAM:  uint64Ptr(24),
		Dtype:    strPtr("float16"),
	})
	requireValidationError(t, err, "revision")

	_, err = GetLLMExecutionTime(testExecutionTimeContext(), &GetLLMExecutionTimeInput{
		Model:    "qwen/qwen3.6-7b",
		Revision: strPtr("123456"),
		MinVRAM:  uint64Ptr(24),
		Dtype:    strPtr("bfloat16"),
	})
	requireValidationError(t, err, "revision")

	_, err = GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{
		Model:      "stabilityai/stable-diffusion-xl-base-1.0",
		Components: strPtr("{not-json"),
		MinVRAM:    uint64Ptr(24),
		Dtype:      strPtr("float16"),
	})
	requireValidationError(t, err, "components")

	_, err = GetVideoExecutionTime(testExecutionTimeContext(), &GetVideoExecutionTimeInput{
		Model:      "wan-ai/wan2.1-t2v-14b",
		Components: strPtr(`{"vae":{"format":"diffusers"}}`),
		MinVRAM:    uint64Ptr(24),
		Dtype:      strPtr("bfloat16"),
	})
	requireValidationError(t, err, "components")

	_, err = GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{
		Model:      "stabilityai/stable-diffusion-xl-base-1.0",
		Components: strPtr(`{"vae":{"format":"diffusers","repo":"madebyollin/sdxl-vae-fp16-fix","revision":"main"}}`),
		MinVRAM:    uint64Ptr(24),
		Dtype:      strPtr("float16"),
	})
	requireValidationError(t, err, "components")
}

func TestGetSDExecutionTimeSuccess(t *testing.T) {
	initExecutionTimeAPITest(t)
	resp, err := GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{
		Model:   "stabilityai/stable-diffusion-xl-base-1.0",
		MinVRAM: uint64Ptr(24),
		Dtype:   strPtr("float16"),
	})
	if err != nil {
		t.Fatalf("GetSDExecutionTime failed: %v", err)
	}
	cfg := config.GetConfig().Task.Pricing.Calibration
	if resp.Data.OverheadSeconds != cfg.InitialSDOverheadSeconds {
		t.Fatalf("unexpected overhead_seconds: %g", resp.Data.OverheadSeconds)
	}
	if resp.Data.SecondsPerSDPixelStep != cfg.InitialSecondsPerSDPixelStep {
		t.Fatalf("unexpected seconds_per_sd_pixel_step: %g", resp.Data.SecondsPerSDPixelStep)
	}
}

func TestGetSDExecutionTimeResolvesOmittedRevisionFromOnlineNodes(t *testing.T) {
	initExecutionTimeAPITest(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	rev := "0123456789abcdef0123456789abcdef01234567"
	entry := dbmodels.ModelFileEntry{
		SourceType: dbmodels.ModelSourceTypeHuggingFace,
		Format:     dbmodels.ImageBaseModelFormat,
		Repository: model,
		Revision:   rev,
	}
	seedOnlineNodeModelEntry(t, "0x0000000000000000000000000000000000000001", entry)
	reqHash := computeRequiredFilesHash(t, []dbmodels.ModelFileEntry{entry})

	record := dbmodels.GPUExecutionCalibration{
		TaskType:               dbmodels.TaskTypeSD,
		GPUName:                "A100",
		GPUVram:                40,
		ModelName:              model,
		DType:                  "float16",
		RequiredModelFilesHash: reqHash.Bytes(),
		QuantizationConfigHash: nullQuantizationHashBytes(t),
		MinVRAMRequirement:     8,
		MaxVRAMRequirement:     40,
		SDOverheadSeconds:      42,
		SDFormulaVersion:       1,
		SecondsPerSDPixelStep:  0.0001,
		SDSuccessSamples:       10,
		LLMFormulaVersion:      2,
	}
	if err := config.GetDB().Create(&record).Error; err != nil {
		t.Fatalf("seed fitted calibration: %v", err)
	}
	if err := service.InitTaskPricing(context.Background(), config.GetDB()); err != nil {
		t.Fatalf("reload task pricing: %v", err)
	}
	resp, err := GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{
		Model:   model,
		MinVRAM: uint64Ptr(24),
		Dtype:   strPtr("float16"),
	})
	if err != nil {
		t.Fatalf("GetSDExecutionTime failed: %v", err)
	}
	if resp.Data.OverheadSeconds != 42 {
		t.Fatalf("expected fitted overhead_seconds 42, got %g", resp.Data.OverheadSeconds)
	}
	if resp.Data.SecondsPerSDPixelStep != 0.0001 {
		t.Fatalf("expected fitted seconds_per_sd_pixel_step 0.0001, got %g", resp.Data.SecondsPerSDPixelStep)
	}
}

func TestGetSDExecutionTimeExplicitRevisionAndComponentsIsolateRecords(t *testing.T) {
	initExecutionTimeAPITest(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	revA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	revB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	vaeRev := "cccccccccccccccccccccccccccccccccccccccc"

	baseEntryA := dbmodels.ModelFileEntry{
		SourceType: dbmodels.ModelSourceTypeHuggingFace,
		Format:     dbmodels.ImageBaseModelFormat,
		Repository: model,
		Revision:   revA,
	}
	baseEntryB := dbmodels.ModelFileEntry{
		SourceType: dbmodels.ModelSourceTypeHuggingFace,
		Format:     dbmodels.ImageBaseModelFormat,
		Repository: model,
		Revision:   revB,
	}
	vaeEntry := dbmodels.ModelFileEntry{
		SourceType: dbmodels.ModelSourceTypeHuggingFace,
		Format:     "diffusers",
		Repository: "madebyollin/sdxl-vae-fp16-fix",
		Revision:   vaeRev,
	}

	hashA := computeRequiredFilesHash(t, []dbmodels.ModelFileEntry{baseEntryA})
	hashB := computeRequiredFilesHash(t, []dbmodels.ModelFileEntry{baseEntryB})
	hashAWithVAE := computeRequiredFilesHash(t, []dbmodels.ModelFileEntry{baseEntryA, vaeEntry})

	rows := []dbmodels.GPUExecutionCalibration{
		{
			TaskType: dbmodels.TaskTypeSD, GPUName: "A100", GPUVram: 40,
			ModelName: model, DType: "float16",
			RequiredModelFilesHash: hashA.Bytes(), QuantizationConfigHash: nullQuantizationHashBytes(t),
			SDOverheadSeconds: 15, SDFormulaVersion: 1, SecondsPerSDPixelStep: 0.0001, SDSuccessSamples: 10,
		},
		{
			TaskType: dbmodels.TaskTypeSD, GPUName: "A100", GPUVram: 40,
			ModelName: model, DType: "float16",
			RequiredModelFilesHash: hashB.Bytes(), QuantizationConfigHash: nullQuantizationHashBytes(t),
			SDOverheadSeconds: 45, SDFormulaVersion: 1, SecondsPerSDPixelStep: 0.0004, SDSuccessSamples: 10,
		},
		{
			TaskType: dbmodels.TaskTypeSD, GPUName: "A100", GPUVram: 40,
			ModelName: model, DType: "float16",
			RequiredModelFilesHash: hashAWithVAE.Bytes(), QuantizationConfigHash: nullQuantizationHashBytes(t),
			SDOverheadSeconds: 25, SDFormulaVersion: 1, SecondsPerSDPixelStep: 0.0002, SDSuccessSamples: 10,
		},
	}
	if err := config.GetDB().Create(&rows).Error; err != nil {
		t.Fatalf("seed calibrations: %v", err)
	}
	if err := service.InitTaskPricing(context.Background(), config.GetDB()); err != nil {
		t.Fatalf("reload task pricing: %v", err)
	}

	respA, err := GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{
		Model:    model,
		Revision: strPtr("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"),
		MinVRAM:  uint64Ptr(24),
		Dtype:    strPtr("float16"),
	})
	if err != nil {
		t.Fatalf("GetSDExecutionTime revA failed: %v", err)
	}
	if respA.Data.OverheadSeconds != 15 || respA.Data.SecondsPerSDPixelStep != 0.0001 {
		t.Fatalf("unexpected revA coefficients: %+v", respA.Data)
	}

	respB, err := GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{
		Model:    model,
		Revision: strPtr(revB),
		MinVRAM:  uint64Ptr(24),
		Dtype:    strPtr("float16"),
	})
	if err != nil {
		t.Fatalf("GetSDExecutionTime revB failed: %v", err)
	}
	if respB.Data.OverheadSeconds != 45 || respB.Data.SecondsPerSDPixelStep != 0.0004 {
		t.Fatalf("unexpected revB coefficients: %+v", respB.Data)
	}

	seedOnlineNodeModelEntry(t, "0x0000000000000000000000000000000000000002", vaeEntry)
	respComp, err := GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{
		Model:      model,
		Revision:   strPtr(revA),
		Components: strPtr(`{"vae":{"format":"diffusers","repo":"madebyollin/sdxl-vae-fp16-fix"}}`),
		MinVRAM:    uint64Ptr(24),
		Dtype:      strPtr("float16"),
	})
	if err != nil {
		t.Fatalf("GetSDExecutionTime components failed: %v", err)
	}
	if respComp.Data.OverheadSeconds != 25 || respComp.Data.SecondsPerSDPixelStep != 0.0002 {
		t.Fatalf("unexpected components coefficients: %+v", respComp.Data)
	}
}

func TestGetSDExecutionTimeUnreadyCalibrationReturnsInitial(t *testing.T) {
	initExecutionTimeAPITest(t)
	model := "stabilityai/stable-diffusion-xl-base-1.0"
	rev := "dddddddddddddddddddddddddddddddddddddddd"
	entry := dbmodels.ModelFileEntry{
		SourceType: dbmodels.ModelSourceTypeHuggingFace,
		Format:     dbmodels.ImageBaseModelFormat,
		Repository: model,
		Revision:   rev,
	}
	reqHash := computeRequiredFilesHash(t, []dbmodels.ModelFileEntry{entry})
	record := dbmodels.GPUExecutionCalibration{
		TaskType: dbmodels.TaskTypeSD, GPUName: "A100", GPUVram: 40,
		ModelName: model, DType: "float16",
		RequiredModelFilesHash: reqHash.Bytes(), QuantizationConfigHash: nullQuantizationHashBytes(t),
		SDOverheadSeconds: 99, SDFormulaVersion: 1, SecondsPerSDPixelStep: 0.009, SDSuccessSamples: 5,
	}
	if err := config.GetDB().Create(&record).Error; err != nil {
		t.Fatalf("seed unready calibration: %v", err)
	}
	if err := service.InitTaskPricing(context.Background(), config.GetDB()); err != nil {
		t.Fatalf("reload task pricing: %v", err)
	}

	resp, err := GetSDExecutionTime(testExecutionTimeContext(), &GetSDExecutionTimeInput{
		Model:    model,
		Revision: strPtr(rev),
		MinVRAM:  uint64Ptr(24),
		Dtype:    strPtr("float16"),
	})
	if err != nil {
		t.Fatalf("GetSDExecutionTime failed: %v", err)
	}
	cfg := config.GetConfig().Task.Pricing.Calibration
	if resp.Data.OverheadSeconds != cfg.InitialSDOverheadSeconds || resp.Data.SecondsPerSDPixelStep != cfg.InitialSecondsPerSDPixelStep {
		t.Fatalf("unready record must fall back to initial, got %+v", resp.Data)
	}
}

func TestGetLLMExecutionTimeSuccess(t *testing.T) {
	initExecutionTimeAPITest(t)
	resp, err := GetLLMExecutionTime(testExecutionTimeContext(), &GetLLMExecutionTimeInput{
		Model:   "qwen/qwen3.6-7b",
		MinVRAM: uint64Ptr(24),
		Dtype:   strPtr("bfloat16"),
	})
	if err != nil {
		t.Fatalf("GetLLMExecutionTime failed: %v", err)
	}
	cfg := config.GetConfig().Task.Pricing.Calibration
	if resp.Data.ConstantSeconds != cfg.InitialLLMConstantSeconds ||
		resp.Data.SecondsPerInputToken != cfg.InitialLLMSecondsPerInputByte*4 ||
		resp.Data.SecondsPerOutputToken != cfg.InitialLLMSecondsPerOutputToken ||
		resp.Data.ModelSwitchSeconds != cfg.InitialLLMModelSwitchSeconds ||
		resp.Data.SecondsPerImage != cfg.InitialLLMSecondsPerImage ||
		resp.Data.SecondsPerMegapixel != cfg.InitialLLMSecondsPerMegapixel {
		t.Fatalf("unexpected LLM coefficients: %+v", resp.Data)
	}
}
