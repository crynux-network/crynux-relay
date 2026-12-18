package nodes

import (
	"context"
	"crynux_relay/config"
	"crynux_relay/models"
	"crynux_relay/service"
	"crypto/ecdsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const nodeCapabilitiesTestPrivateKey = "420fcabfd5dbb55215490693062e6e530840c64de837d071f0d9da21aaac861e"

func initNodeCapabilitiesAPITest(t *testing.T) {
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
		&models.Node{},
		&models.NodeModel{},
		&models.ModelFile{},
		&models.NodeInMemoryModel{},
		&models.NodeModelDownloadSelection{},
		&models.NodeNameCount{},
		&models.NetworkNodeData{},
	); err != nil {
		t.Fatalf("failed to migrate db: %v", err)
	}
}

func testModelFileEntry(revision string) models.ModelFileEntry {
	return models.ModelFileEntry{
		SourceType:   models.ModelSourceTypeHuggingFace,
		Repository:   "org/model-new",
		Revision:     revision,
		FormatKwargs: map[string]any{},
	}
}

func signedNodeCapabilitiesInput(t *testing.T) *NodeCapabilitiesInputWithSignature {
	t.Helper()
	return signedNodeCapabilitiesInputWithFiles(t, []models.ModelFileEntry{testModelFileEntry("rev-1")})
}

func testNodePrivateKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	privateKey, err := crypto.HexToECDSA(nodeCapabilitiesTestPrivateKey)
	if err != nil {
		t.Fatalf("failed to parse private key: %v", err)
	}
	return privateKey
}

func testNodeAddress(t *testing.T) string {
	t.Helper()
	return crypto.PubkeyToAddress(testNodePrivateKey(t).PublicKey).Hex()
}

func signNodeTestInput(t *testing.T, input interface{}) (int64, string) {
	t.Helper()
	return signNodeTestInputWithKey(t, input, testNodePrivateKey(t))
}

func signNodeTestInputWithKey(t *testing.T, input interface{}, key *ecdsa.PrivateKey) (int64, string) {
	t.Helper()
	timestamp := time.Now().Unix()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatalf("failed to marshal input: %v", err)
	}
	var canonical interface{}
	if err := json.Unmarshal(data, &canonical); err != nil {
		t.Fatalf("failed to canonicalize input: %v", err)
	}
	data, err = json.Marshal(canonical)
	if err != nil {
		t.Fatalf("failed to marshal canonical input: %v", err)
	}
	hash := crypto.Keccak256Hash(append(data, []byte(strconv.FormatInt(timestamp, 10))...))
	signature, err := crypto.Sign(hash.Bytes(), key)
	if err != nil {
		t.Fatalf("failed to sign input: %v", err)
	}
	return timestamp, hexutil.Encode(signature)
}

func signedNodeCapabilitiesInputWithFiles(t *testing.T, modelFiles []models.ModelFileEntry) *NodeCapabilitiesInputWithSignature {
	t.Helper()
	input := NodeCapabilitiesInput{
		Address:    testNodeAddress(t),
		GPUName:    "RTX 4090+docker",
		GPUVram:    24,
		Version:    "2.1.0",
		ModelFiles: modelFiles,
	}
	timestamp, signature := signNodeTestInput(t, input)
	return &NodeCapabilitiesInputWithSignature{
		NodeCapabilitiesInput: input,
		Timestamp:             timestamp,
		Signature:             signature,
	}
}

func newNodeCapabilitiesTestContext(address string) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v2/node/"+address+"/capabilities", nil)
	return c
}

func TestSyncNodeCapabilitiesAPIUpdatesJoinedNode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initNodeCapabilitiesAPITest(t)
	input := signedNodeCapabilitiesInput(t)
	node := models.Node{
		Address:      input.Address,
		Network:      "base",
		Status:       models.NodeStatusAvailable,
		GPUName:      "RTX 3090+docker",
		GPUVram:      24,
		MajorVersion: 1,
	}
	if err := config.GetDB().Create(&node).Error; err != nil {
		t.Fatalf("failed to create node: %v", err)
	}
	if err := config.GetDB().Create(&models.NetworkNodeData{
		Address: node.Address, Network: node.Network, CardModel: node.GPUName, VRam: int(node.GPUVram),
	}).Error; err != nil {
		t.Fatalf("failed to create network node data: %v", err)
	}
	if err := config.GetDB().Transaction(func(tx *gorm.DB) error {
		return service.IncrementNodeNameCountTx(context.Background(), tx, &node)
	}); err != nil {
		t.Fatalf("failed to create node name count: %v", err)
	}

	c := newNodeCapabilitiesTestContext(input.Address)
	response, err := SyncNodeCapabilities(c, input)
	if err != nil {
		t.Fatalf("capability sync API failed: %v", err)
	}
	if response == nil {
		t.Fatal("expected response")
	}
	updated, err := models.GetNodeByAddress(c.Request.Context(), config.GetDB(), node.Address)
	if err != nil {
		t.Fatalf("failed to load updated node: %v", err)
	}
	rows, err := models.ListNodeModelFileRows(c.Request.Context(), config.GetDB(), node.Address)
	if err != nil {
		t.Fatalf("failed to load node model files: %v", err)
	}
	if updated.GPUName != input.GPUName || updated.MajorVersion != 2 || len(rows) != 1 {
		t.Fatalf("unexpected updated node: %#v, model files: %d", updated, len(rows))
	}
}

func TestSyncNodeCapabilitiesAPIRejectsInvalidModelFiles(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initNodeCapabilitiesAPITest(t)
	cases := map[string][]models.ModelFileEntry{
		"missing":        nil,
		"empty revision": {testModelFileEntry("")},
	}
	for name, files := range cases {
		input := signedNodeCapabilitiesInputWithFiles(t, files)
		c := newNodeCapabilitiesTestContext(input.Address)
		if _, err := SyncNodeCapabilities(c, input); err == nil {
			t.Fatalf("%s: expected validation error", name)
		}
	}
}

func TestSyncNodeCapabilitiesAPIRejectsQuitNode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initNodeCapabilitiesAPITest(t)
	input := signedNodeCapabilitiesInput(t)
	if err := config.GetDB().Create(&models.Node{
		Address: input.Address,
		Status:  models.NodeStatusQuit,
	}).Error; err != nil {
		t.Fatalf("failed to create node: %v", err)
	}

	c := newNodeCapabilitiesTestContext(input.Address)
	if _, err := SyncNodeCapabilities(c, input); err == nil {
		t.Fatal("expected quit node capability sync to fail")
	}
}
