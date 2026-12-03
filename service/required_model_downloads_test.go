package service

import (
	"bytes"
	"context"
	"crynux_relay/config"
	"crynux_relay/models"
	"testing"
	"time"

	"gorm.io/gorm"
)

func setRequiredModelsByVRAMForTest(t *testing.T, items []config.RequiredModelsByVRAMConfig) {
	t.Helper()
	cfg := config.GetConfig()
	original := cfg.ModelDistribution.RequiredModelsByVRAM
	cfg.ModelDistribution.RequiredModelsByVRAM = items
	t.Cleanup(func() {
		cfg.ModelDistribution.RequiredModelsByVRAM = original
	})
}

func requiredLLMConfigItem(minVRAM uint64, repository, revision string) config.RequiredModelsByVRAMConfig {
	return config.RequiredModelsByVRAMConfig{
		MinVRAM:  minVRAM,
		TaskType: uint8(models.TaskTypeLLM),
		ModelFiles: []config.RequiredModelFileEntryConfig{{
			SourceType: models.ModelSourceTypeHuggingFace,
			Repository: repository,
			Revision:   revision,
		}},
	}
}

func TestEnsureRequiredModelDownloadsMatchesMinVRAM(t *testing.T) {
	initModelDistributionTest(t)
	db := config.GetDB()
	ctx := context.Background()

	setRequiredModelsByVRAMForTest(t, []config.RequiredModelsByVRAMConfig{
		requiredLLMConfigItem(24, "org/model-24", "rev-24"),
		requiredLLMConfigItem(48, "org/model-48", "rev-48"),
	})

	low := newDistributionTestNode("0xlow")
	low.GPUVram = 16
	mid := newDistributionTestNode("0xmid")
	mid.GPUVram = 24
	high := newDistributionTestNode("0xhigh")
	high.GPUVram = 48
	for _, node := range []models.Node{low, mid, high} {
		if err := db.Create(&node).Error; err != nil {
			t.Fatalf("create node: %v", err)
		}
	}

	if err := EnsureRequiredModelDownloads(ctx, db, &low); err != nil {
		t.Fatalf("ensure low: %v", err)
	}
	if count := countDownloadModelEvents(t); count != 0 {
		t.Fatalf("expected no download for VRAM below min, got %d", count)
	}

	if err := EnsureRequiredModelDownloads(ctx, db, &mid); err != nil {
		t.Fatalf("ensure mid: %v", err)
	}
	if count := countDownloadModelEvents(t); count != 1 {
		t.Fatalf("expected one download for 24GB node, got %d", count)
	}

	if err := EnsureRequiredModelDownloads(ctx, db, &high); err != nil {
		t.Fatalf("ensure high: %v", err)
	}
	if count := countDownloadModelEvents(t); count != 3 {
		t.Fatalf("expected three downloads after 48GB node (two tiers), got %d", count)
	}

	selections, err := models.GetAllNodeModelDownloadSelections(ctx, db)
	if err != nil {
		t.Fatalf("load selections: %v", err)
	}
	if len(selections) != 3 {
		t.Fatalf("expected three selections, got %d", len(selections))
	}
}

func TestEnsureRequiredModelDownloadsIdempotent(t *testing.T) {
	initModelDistributionTest(t)
	db := config.GetDB()
	ctx := context.Background()

	setRequiredModelsByVRAMForTest(t, []config.RequiredModelsByVRAMConfig{
		requiredLLMConfigItem(24, "org/model-idem", "rev-1"),
	})

	node := newDistributionTestNode("0xidem")
	if err := db.Create(&node).Error; err != nil {
		t.Fatalf("create node: %v", err)
	}

	if err := EnsureRequiredModelDownloads(ctx, db, &node); err != nil {
		t.Fatalf("first ensure: %v", err)
	}
	if err := EnsureRequiredModelDownloads(ctx, db, &node); err != nil {
		t.Fatalf("second ensure: %v", err)
	}
	if count := countDownloadModelEvents(t); count != 1 {
		t.Fatalf("expected one download with pending selection, got %d", count)
	}

	seedNodeModelFiles(t, db, node.Address, testModelFile(t, "org/model-idem", "rev-1"))
	if err := EnsureRequiredModelDownloads(ctx, db, &node); err != nil {
		t.Fatalf("ensure after inventory: %v", err)
	}
	if count := countDownloadModelEvents(t); count != 1 {
		t.Fatalf("expected no download when inventory covers the set, got %d", count)
	}
}

func TestCleanupSelectionsKeepsRequiredPending(t *testing.T) {
	initModelDistributionTest(t)
	db := config.GetDB()
	ctx := context.Background()
	now := time.Now().UTC()

	exact := []models.Hash32{testModelFileHash(t, "org/required", "rev-1")}
	setRequiredModelsByVRAMForTest(t, []config.RequiredModelsByVRAMConfig{
		requiredLLMConfigItem(24, "org/required", "rev-1"),
	})

	pending := models.NewNodeModelDownloadSelection(exact, nil, "0xpending", 24, now, now.Add(time.Hour))
	completed := models.NewNodeModelDownloadSelection(exact, nil, "0xdone", 24, now.Add(-time.Hour), now.Add(time.Hour))
	completed.Status = models.NodeModelDownloadSelectionCompleted
	staleExact := []models.Hash32{testModelFileHash(t, "org/stale", "rev-1")}
	stale := models.NewNodeModelDownloadSelection(staleExact, nil, "0xstale", 24, now, now.Add(time.Hour))
	for _, selection := range []*models.NodeModelDownloadSelection{pending, completed, stale} {
		if err := models.CreateNodeModelDownloadSelection(ctx, db, selection); err != nil {
			t.Fatalf("create selection: %v", err)
		}
	}

	if err := runModelDistributionRound(ctx, db); err != nil {
		t.Fatalf("round: %v", err)
	}

	selections, err := models.GetAllNodeModelDownloadSelections(ctx, db)
	if err != nil {
		t.Fatalf("load selections: %v", err)
	}
	if len(selections) != 1 {
		t.Fatalf("expected only the required pending selection to remain, got %d", len(selections))
	}
	if selections[0].NodeAddress != "0xpending" ||
		!bytes.Equal(selections[0].ModelFileHash, models.DistributionKey(exact, nil).Bytes()) {
		t.Fatalf("unexpected remaining selection: %+v", selections[0])
	}
}

func TestSyncNodeCapabilitiesEmitsRequiredModelDownload(t *testing.T) {
	initModelDistributionTest(t)
	db := config.GetDB()
	ctx := context.Background()
	resetNodeNamePolicyCacheForTest()

	setRequiredModelsByVRAMForTest(t, []config.RequiredModelsByVRAMConfig{
		requiredLLMConfigItem(24, "org/caps-model", "rev-1"),
	})

	if err := db.AutoMigrate(
		&models.NodeNameCount{},
		&models.NetworkNodeData{},
	); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	node := newDistributionTestNode("0xcaps")
	node.MajorVersion = 1
	node.MinorVersion = 0
	node.PatchVersion = 0
	if err := db.Create(&node).Error; err != nil {
		t.Fatalf("create node: %v", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		return IncrementNodeNameCountTx(ctx, tx, &node)
	}); err != nil {
		t.Fatalf("seed node name count: %v", err)
	}
	networkData := models.NetworkNodeData{
		Address:   node.Address,
		Network:   "test",
		CardModel: node.GPUName,
		VRam:      int(node.GPUVram),
	}
	if err := db.Create(&networkData).Error; err != nil {
		t.Fatalf("create network data: %v", err)
	}
	if err := InitNodeIndex(ctx, db); err != nil {
		t.Fatalf("init node index: %v", err)
	}
	if err := RefreshNodeNameCountCache(ctx, db); err != nil {
		t.Fatalf("refresh node name count cache: %v", err)
	}

	if err := SyncNodeCapabilities(ctx, db, node.Address, NodeCapabilities{
		GPUName:      node.GPUName,
		GPUVram:      node.GPUVram,
		MajorVersion: node.MajorVersion,
		MinorVersion: node.MinorVersion,
		PatchVersion: node.PatchVersion,
		ModelFiles:   nil,
	}); err != nil {
		t.Fatalf("sync capabilities: %v", err)
	}

	if count := countDownloadModelEvents(t); count != 1 {
		t.Fatalf("expected one DownloadModel after capabilities sync, got %d", count)
	}
	selections, err := models.GetNodeModelDownloadSelectionsByNodeAddress(ctx, db, node.Address)
	if err != nil {
		t.Fatalf("load selections: %v", err)
	}
	if len(selections) != 1 || selections[0].Status != models.NodeModelDownloadSelectionPending {
		t.Fatalf("unexpected selections: %+v", selections)
	}
}

func TestEnsureRequiredModelDownloadsForOnlineNodesEmitsForAvailableAndBusy(t *testing.T) {
	initModelDistributionTest(t)
	db := config.GetDB()
	ctx := context.Background()

	setRequiredModelsByVRAMForTest(t, []config.RequiredModelsByVRAMConfig{
		requiredLLMConfigItem(24, "org/online-model", "rev-1"),
	})

	available := newDistributionTestNode("0xonline-available")
	busy := newDistributionTestNode("0xonline-busy")
	busy.Status = models.NodeStatusBusy
	paused := newDistributionTestNode("0xonline-paused")
	paused.Status = models.NodeStatusPaused
	quit := newDistributionTestNode("0xonline-quit")
	quit.Status = models.NodeStatusQuit
	for _, node := range []models.Node{available, busy, paused, quit} {
		if err := db.Create(&node).Error; err != nil {
			t.Fatalf("create node: %v", err)
		}
	}

	if err := EnsureRequiredModelDownloadsForOnlineNodes(ctx, db); err != nil {
		t.Fatalf("ensure online nodes: %v", err)
	}
	if count := countDownloadModelEvents(t); count != 2 {
		t.Fatalf("expected downloads for Available and Busy only, got %d", count)
	}

	for _, address := range []string{available.Address, busy.Address} {
		selections, err := models.GetNodeModelDownloadSelectionsByNodeAddress(ctx, db, address)
		if err != nil {
			t.Fatalf("load selections for %s: %v", address, err)
		}
		if len(selections) != 1 || selections[0].Status != models.NodeModelDownloadSelectionPending {
			t.Fatalf("unexpected selections for %s: %+v", address, selections)
		}
	}
	for _, address := range []string{paused.Address, quit.Address} {
		selections, err := models.GetNodeModelDownloadSelectionsByNodeAddress(ctx, db, address)
		if err != nil {
			t.Fatalf("load selections for %s: %v", address, err)
		}
		if len(selections) != 0 {
			t.Fatalf("expected no selections for %s, got %+v", address, selections)
		}
	}
}

func TestEnsureRequiredModelDownloadsForOnlineNodesIdempotentAndSkipsCovered(t *testing.T) {
	initModelDistributionTest(t)
	db := config.GetDB()
	ctx := context.Background()

	setRequiredModelsByVRAMForTest(t, []config.RequiredModelsByVRAMConfig{
		requiredLLMConfigItem(24, "org/online-idem", "rev-1"),
	})

	pendingNode := newDistributionTestNode("0xonline-pending")
	coveredNode := newDistributionTestNode("0xonline-covered")
	for _, node := range []models.Node{pendingNode, coveredNode} {
		if err := db.Create(&node).Error; err != nil {
			t.Fatalf("create node: %v", err)
		}
	}
	seedNodeModelFiles(t, db, coveredNode.Address, testModelFile(t, "org/online-idem", "rev-1"))

	if err := EnsureRequiredModelDownloadsForOnlineNodes(ctx, db); err != nil {
		t.Fatalf("first ensure online nodes: %v", err)
	}
	if count := countDownloadModelEvents(t); count != 1 {
		t.Fatalf("expected one download for uncovered node, got %d", count)
	}
	if err := EnsureRequiredModelDownloadsForOnlineNodes(ctx, db); err != nil {
		t.Fatalf("second ensure online nodes: %v", err)
	}
	if count := countDownloadModelEvents(t); count != 1 {
		t.Fatalf("expected no additional download with pending selection, got %d", count)
	}
}

func TestEnsureRequiredModelDownloadsForOnlineNodesRetriesExpired(t *testing.T) {
	initModelDistributionTest(t)
	db := config.GetDB()
	ctx := context.Background()
	now := time.Now().UTC()

	setRequiredModelsByVRAMForTest(t, []config.RequiredModelsByVRAMConfig{
		requiredLLMConfigItem(24, "org/online-expired", "rev-1"),
	})

	node := newDistributionTestNode("0xonline-expired")
	if err := db.Create(&node).Error; err != nil {
		t.Fatalf("create node: %v", err)
	}

	exact := []models.Hash32{testModelFileHash(t, "org/online-expired", "rev-1")}
	selection := models.NewNodeModelDownloadSelection(exact, nil, node.Address, 24, now.Add(-2*time.Hour), now.Add(-time.Hour))
	if err := models.CreateNodeModelDownloadSelection(ctx, db, selection); err != nil {
		t.Fatalf("create selection: %v", err)
	}
	if err := models.ExpireNodeModelDownloadSelections(ctx, db, now); err != nil {
		t.Fatalf("expire selections: %v", err)
	}

	if err := EnsureRequiredModelDownloadsForOnlineNodes(ctx, db); err != nil {
		t.Fatalf("ensure online nodes: %v", err)
	}
	if count := countDownloadModelEvents(t); count != 1 {
		t.Fatalf("expected one DownloadModel after expired selection, got %d", count)
	}
	selections, err := models.GetNodeModelDownloadSelectionsByNodeAddress(ctx, db, node.Address)
	if err != nil {
		t.Fatalf("load selections: %v", err)
	}
	pendingCount := 0
	for _, s := range selections {
		if s.Status == models.NodeModelDownloadSelectionPending {
			pendingCount++
		}
	}
	if pendingCount != 1 {
		t.Fatalf("expected one pending selection after retry, got %+v", selections)
	}
}

func TestEnsureRequiredModelDownloadsForOnlineNodesEmptyConfig(t *testing.T) {
	initModelDistributionTest(t)
	db := config.GetDB()
	ctx := context.Background()

	setRequiredModelsByVRAMForTest(t, nil)

	node := newDistributionTestNode("0xonline-empty")
	if err := db.Create(&node).Error; err != nil {
		t.Fatalf("create node: %v", err)
	}

	if err := EnsureRequiredModelDownloadsForOnlineNodes(ctx, db); err != nil {
		t.Fatalf("ensure online nodes: %v", err)
	}
	if count := countDownloadModelEvents(t); count != 0 {
		t.Fatalf("expected no downloads with empty required models, got %d", count)
	}
}

func TestEnsureRequiredModelDownloadsForOnlineNodesReturnsError(t *testing.T) {
	initModelDistributionTest(t)
	db := config.GetDB()

	setRequiredModelsByVRAMForTest(t, []config.RequiredModelsByVRAMConfig{
		requiredLLMConfigItem(24, "org/online-err", "rev-1"),
	})

	node := newDistributionTestNode("0xonline-err")
	if err := db.Create(&node).Error; err != nil {
		t.Fatalf("create node: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := EnsureRequiredModelDownloadsForOnlineNodes(ctx, db); err == nil {
		t.Fatal("expected error from canceled context")
	}
}

func exclusiveLLMConfigItem(minVRAM uint64, repository, revision string) config.RequiredModelsByVRAMConfig {
	item := requiredLLMConfigItem(minVRAM, repository, revision)
	item.Exclusive = true
	return item
}

func matchedMinVRAMs(items []config.RequiredModelsByVRAMConfig, gpuVram uint64) []uint64 {
	matched := requiredModelsMatchingVRAM(items, gpuVram)
	result := make([]uint64, 0, len(matched))
	for _, item := range matched {
		result = append(result, item.MinVRAM)
	}
	return result
}

func TestRequiredModelsMatchingVRAMExclusiveTiers(t *testing.T) {
	items := []config.RequiredModelsByVRAMConfig{
		exclusiveLLMConfigItem(24, "org/tier-24", "rev-1"),
		exclusiveLLMConfigItem(32, "org/tier-32", "rev-1"),
		requiredLLMConfigItem(80, "org/tier-80", "rev-1"),
	}

	tests := []struct {
		gpuVram uint64
		want    []uint64
	}{
		{gpuVram: 16, want: []uint64{}},
		{gpuVram: 24, want: []uint64{24}},
		{gpuVram: 31, want: []uint64{24}},
		{gpuVram: 32, want: []uint64{32}},
		{gpuVram: 48, want: []uint64{32}},
		{gpuVram: 79, want: []uint64{32}},
		{gpuVram: 80, want: []uint64{80}},
		{gpuVram: 96, want: []uint64{80}},
	}
	for _, tt := range tests {
		got := matchedMinVRAMs(items, tt.gpuVram)
		if len(got) != len(tt.want) {
			t.Fatalf("gpu %d: expected %v, got %v", tt.gpuVram, tt.want, got)
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Fatalf("gpu %d: expected %v, got %v", tt.gpuVram, tt.want, got)
			}
		}
	}
}

func TestRequiredModelsMatchingVRAMExclusiveWithoutHigherTier(t *testing.T) {
	items := []config.RequiredModelsByVRAMConfig{
		exclusiveLLMConfigItem(24, "org/top-24", "rev-1"),
	}
	if got := matchedMinVRAMs(items, 96); len(got) != 1 || got[0] != 24 {
		t.Fatalf("expected exclusive top tier to match 96GB node, got %v", got)
	}
}

func TestRequiredModelsMatchingVRAMExclusiveIgnoresOtherTaskType(t *testing.T) {
	video := exclusiveLLMConfigItem(24, "org/video-24", "rev-1")
	video.TaskType = uint8(models.TaskTypeVideo)
	videoHigher := requiredLLMConfigItem(32, "org/video-32", "rev-1")
	videoHigher.TaskType = uint8(models.TaskTypeVideo)
	llmHigher := requiredLLMConfigItem(28, "org/llm-28", "rev-1")

	items := []config.RequiredModelsByVRAMConfig{video, videoHigher, llmHigher}
	got := matchedMinVRAMs(items, 30)
	if len(got) != 2 || got[0] != 24 || got[1] != 28 {
		t.Fatalf("expected video 24 exclusive and LLM 28 to match 30GB node, got %v", got)
	}
}

func TestEnsureRequiredModelDownloadsExclusiveTiers(t *testing.T) {
	initModelDistributionTest(t)
	db := config.GetDB()
	ctx := context.Background()

	setRequiredModelsByVRAMForTest(t, []config.RequiredModelsByVRAMConfig{
		exclusiveLLMConfigItem(24, "org/excl-24", "rev-1"),
		requiredLLMConfigItem(32, "org/excl-32", "rev-1"),
	})

	mid := newDistributionTestNode("0xexcl-mid")
	mid.GPUVram = 24
	high := newDistributionTestNode("0xexcl-high")
	high.GPUVram = 40
	for _, node := range []models.Node{mid, high} {
		if err := db.Create(&node).Error; err != nil {
			t.Fatalf("create node: %v", err)
		}
	}

	if err := EnsureRequiredModelDownloads(ctx, db, &mid); err != nil {
		t.Fatalf("ensure mid: %v", err)
	}
	if err := EnsureRequiredModelDownloads(ctx, db, &high); err != nil {
		t.Fatalf("ensure high: %v", err)
	}
	if count := countDownloadModelEvents(t); count != 2 {
		t.Fatalf("expected one download per node, got %d", count)
	}

	exclusiveSet := models.DistributionKey([]models.Hash32{testModelFileHash(t, "org/excl-24", "rev-1")}, nil).Bytes()
	sharedSet := models.DistributionKey([]models.Hash32{testModelFileHash(t, "org/excl-32", "rev-1")}, nil).Bytes()

	midSelections, err := models.GetNodeModelDownloadSelectionsByNodeAddress(ctx, db, mid.Address)
	if err != nil {
		t.Fatalf("load mid selections: %v", err)
	}
	if len(midSelections) != 1 || !bytes.Equal(midSelections[0].ModelFileHash, exclusiveSet) {
		t.Fatalf("expected 24GB node to receive only the exclusive 24 set, got %+v", midSelections)
	}

	highSelections, err := models.GetNodeModelDownloadSelectionsByNodeAddress(ctx, db, high.Address)
	if err != nil {
		t.Fatalf("load high selections: %v", err)
	}
	if len(highSelections) != 1 || !bytes.Equal(highSelections[0].ModelFileHash, sharedSet) {
		t.Fatalf("expected 40GB node to receive only the 32 set, got %+v", highSelections)
	}
}
