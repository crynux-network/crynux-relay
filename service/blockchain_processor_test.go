package service

import (
	"context"
	"crynux_relay/blockchain"
	"crynux_relay/blockchain/bindings"
	"crynux_relay/models"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestProcessNodeStakingReceiptLogsHandlesNodeSlashed(t *testing.T) {
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	receiptLog := &types.Log{}

	var slashedNode common.Address
	err := processNodeStakingReceiptLogsWithParsers([]*types.Log{receiptLog}, nodeStakingReceiptLogParsers{
		parseNodeSlashed: func(receiptLog types.Log) (*bindings.NodeStakingNodeSlashed, error) {
			return &bindings.NodeStakingNodeSlashed{NodeAddress: nodeAddress}, nil
		},
	}, nodeStakingReceiptLogHandlers{
		onNodeSlashed: func(event *bindings.NodeStakingNodeSlashed) error {
			slashedNode = event.NodeAddress
			return nil
		},
	})
	if err != nil {
		t.Fatalf("processNodeStakingReceiptLogs returned error: %v", err)
	}
	if slashedNode != nodeAddress {
		t.Fatalf("expected node slash handler to receive node %s, got %s", nodeAddress.Hex(), slashedNode.Hex())
	}
}

func TestFilterReceiptLogsByContractRoutesByAddress(t *testing.T) {
	nodeStakingAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	delegatedStakingAddress := common.HexToAddress("0x00000000000000000000000000000000000000BB")
	otherAddress := common.HexToAddress("0x00000000000000000000000000000000000000CC")

	nodeLog := &types.Log{Address: nodeStakingAddress}
	delegatedLog := &types.Log{Address: delegatedStakingAddress}
	otherLog := &types.Log{Address: otherAddress}

	nodeLogs, delegatedLogs := filterReceiptLogsByContract(
		[]*types.Log{nodeLog, delegatedLog, otherLog},
		nodeStakingAddress.Hex(),
		delegatedStakingAddress.Hex(),
	)

	if len(nodeLogs) != 1 || nodeLogs[0] != nodeLog {
		t.Fatalf("expected one node staking log, got %d", len(nodeLogs))
	}
	if len(delegatedLogs) != 1 || delegatedLogs[0] != delegatedLog {
		t.Fatalf("expected one delegated staking log, got %d", len(delegatedLogs))
	}
}

func TestRelayAccountDepositTransferRequiresPositiveValueAndEmptyInput(t *testing.T) {
	depositAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	recipientAddress := common.HexToAddress("0x00000000000000000000000000000000000000BB")

	nativeTransfer := &blockchain.TransactionTransfer{
		To:    &depositAddress,
		Value: big.NewInt(10),
	}
	if !isRelayAccountDepositTransfer(nativeTransfer, depositAddress.Hex()) {
		t.Fatal("expected positive native transfer to deposit address to be a relay account deposit")
	}

	contractCall := &blockchain.TransactionTransfer{
		To:    &depositAddress,
		Value: big.NewInt(10),
		Input: []byte{0x01},
	}
	if isRelayAccountDepositTransfer(contractCall, depositAddress.Hex()) {
		t.Fatal("expected non-empty input transaction to be skipped as a relay account deposit")
	}

	otherTransfer := &blockchain.TransactionTransfer{
		To:    &recipientAddress,
		Value: big.NewInt(10),
	}
	if isRelayAccountDepositTransfer(otherTransfer, depositAddress.Hex()) {
		t.Fatal("expected native transfer to another address to be skipped as a relay account deposit")
	}

	zeroValueTransfer := &blockchain.TransactionTransfer{
		To:    &depositAddress,
		Value: big.NewInt(0),
	}
	if isRelayAccountDepositTransfer(zeroValueTransfer, depositAddress.Hex()) {
		t.Fatal("expected zero-value transfer to be skipped as a relay account deposit")
	}
}

func TestParseERC20DepositLogCreditsTransferFromAddress(t *testing.T) {
	tokenAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	depositAddress := common.HexToAddress("0x00000000000000000000000000000000000000BB")
	fromAddress := common.HexToAddress("0x00000000000000000000000000000000000000CC")
	amount := big.NewInt(1000)

	depositLog, ok := parseERC20DepositLog("base-sepolia", tokenAddress.Hex(), depositAddress.Hex(), types.Log{
		Address: tokenAddress,
		Topics: []common.Hash{
			erc20TransferTopic,
			addressTopic(fromAddress.Hex()),
			addressTopic(depositAddress.Hex()),
		},
		Data: amount.Bytes(),
	})
	if !ok {
		t.Fatal("expected ERC20 transfer to deposit address to be parsed")
	}
	if depositLog.fromAddress != fromAddress.Hex() {
		t.Fatalf("expected deposit to be credited to Transfer from %s, got %s", fromAddress.Hex(), depositLog.fromAddress)
	}
	if depositLog.amount.Cmp(amount) != 0 {
		t.Fatalf("expected deposit amount %s, got %s", amount.String(), depositLog.amount.String())
	}
}

func TestParseERC20DepositLogSkipsZeroFromAddress(t *testing.T) {
	tokenAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	depositAddress := common.HexToAddress("0x00000000000000000000000000000000000000BB")

	_, ok := parseERC20DepositLog("base-sepolia", tokenAddress.Hex(), depositAddress.Hex(), types.Log{
		Address: tokenAddress,
		Topics: []common.Hash{
			erc20TransferTopic,
			addressTopic((common.Address{}).Hex()),
			addressTopic(depositAddress.Hex()),
		},
		Data: big.NewInt(1000).Bytes(),
	})
	if ok {
		t.Fatal("expected ERC20 transfer from zero address to be skipped")
	}
}

func setupBlockchainProcessorTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open test db: %v", err)
	}
	registerTaskModelColumnDefaults(db)
	if err := db.AutoMigrate(
		&models.Node{},
		&models.NodeModel{},
		&models.ModelFile{},
		&models.NodeInMemoryModel{},
		&models.NodeModelDownloadSelection{},
		&models.Delegation{},
		&models.Event{},
		&models.DelegatedSlashJob{},
		&models.DelegatedStakingSlashRecord{},
		&models.NetworkNodeData{},
		&models.NodeNameCount{},
		&models.VestingRecord{},
	); err != nil {
		t.Fatalf("failed to migrate test db: %v", err)
	}
	if err := db.Exec("CREATE UNIQUE INDEX idx_network_node_data_address_test ON network_node_data(address)").Error; err != nil {
		t.Fatalf("failed to create network node data address index: %v", err)
	}
	resetBlockchainProcessorTestCaches()
	return db
}

func resetBlockchainProcessorTestCaches() {
	globalDelegationCaches = map[string]*delegationCache{
		"network-a": newTestDelegationCache(),
		"network-b": newTestDelegationCache(),
	}
	globalDelegatorShareCache = &DelegatorShareCache{delegatorShares: make(map[string]uint8)}
	globalMaxStaking = newMaxStaking()
	globalNodeVestingStakeCache = newNodeVestingStakeCache()
	resetNodeNamePolicyCacheForTest()
}

func newTestDelegationCache() *delegationCache {
	return &delegationCache{
		nodeDelegations: make(map[string]map[string]*big.Int),
		userDelegations: make(map[string]map[string]*big.Int),
		userStakeAmount: make(map[string]*big.Int),
		nodeStakeAmount: make(map[string]*big.Int),
	}
}

func seedTestNode(t *testing.T, db *gorm.DB, address string, network string, status models.NodeStatus, stakeAmount int64) models.Node {
	t.Helper()
	node := models.Node{
		Address:        address,
		Network:        network,
		Status:         status,
		GPUName:        "A100",
		GPUVram:        40,
		MajorVersion:   1,
		MinorVersion:   2,
		PatchVersion:   3,
		QOSScore:       1,
		StakeAmount:    models.BigInt{Int: *big.NewInt(stakeAmount)},
		DelegatorShare: 20,
		JoinTime:       time.Now(),
	}
	if err := db.Create(&node).Error; err != nil {
		t.Fatalf("failed to seed node: %v", err)
	}
	return node
}

func countEvents(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var count int64
	if err := db.Model(&models.Event{}).Count(&count).Error; err != nil {
		t.Fatalf("failed to count events: %v", err)
	}
	return count
}

func TestGetOrCreateDelegatedSlashJobCreatesNewJobAfterCompletedJob(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	if err := db.Create(&models.DelegatedSlashJob{
		NodeAddress: nodeAddress.Hex(),
		Network:     "network-a",
		Status:      models.DelegatedSlashJobStatusCompleted,
	}).Error; err != nil {
		t.Fatalf("failed to seed completed delegated slash job: %v", err)
	}

	job, err := getOrCreateDelegatedSlashJob(ctx, db, &bindings.NodeStakingNodeSlashed{
		NodeAddress: nodeAddress,
		Raw: types.Log{
			TxHash: common.HexToHash("0x01"),
			Index:  2,
		},
	}, "network-a")
	if err != nil {
		t.Fatalf("getOrCreateDelegatedSlashJob failed: %v", err)
	}
	if job.Status != models.DelegatedSlashJobStatusPending {
		t.Fatalf("expected new job to be pending, got %s", job.Status)
	}

	var jobs []models.DelegatedSlashJob
	if err := db.Order("id").Find(&jobs, "node_address = ? AND network = ?", nodeAddress.Hex(), "network-a").Error; err != nil {
		t.Fatalf("failed to load delegated slash jobs: %v", err)
	}
	if len(jobs) != 2 {
		t.Fatalf("expected completed history job and new pending job, got %d", len(jobs))
	}
	if jobs[0].Status != models.DelegatedSlashJobStatusCompleted || jobs[1].Status != models.DelegatedSlashJobStatusPending {
		t.Fatalf("expected completed then pending jobs, got %s then %s", jobs[0].Status, jobs[1].Status)
	}
}

func TestGetOrCreateDelegatedSlashJobReusesSameNodeSlashEventJob(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	event := &bindings.NodeStakingNodeSlashed{
		NodeAddress: nodeAddress,
		Raw: types.Log{
			TxHash: common.HexToHash("0x01"),
			Index:  2,
		},
	}

	firstJob, err := getOrCreateDelegatedSlashJob(ctx, db, event, "network-a")
	if err != nil {
		t.Fatalf("first getOrCreateDelegatedSlashJob failed: %v", err)
	}
	if err := db.Model(firstJob).Update("status", models.DelegatedSlashJobStatusCompleted).Error; err != nil {
		t.Fatalf("failed to complete delegated slash job: %v", err)
	}

	secondJob, err := getOrCreateDelegatedSlashJob(ctx, db, event, "network-a")
	if err != nil {
		t.Fatalf("second getOrCreateDelegatedSlashJob failed: %v", err)
	}
	if secondJob.ID != firstJob.ID {
		t.Fatalf("expected repeated node slash event to reuse job %d, got %d", firstJob.ID, secondJob.ID)
	}

	var count int64
	if err := db.Model(&models.DelegatedSlashJob{}).Where("node_address = ? AND network = ?", nodeAddress.Hex(), "network-a").Count(&count).Error; err != nil {
		t.Fatalf("failed to count delegated slash jobs: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected one job for repeated node slash event, got %d", count)
	}
}

func TestNodeStakedSkipsMismatchedNetwork(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	seedTestNode(t, db, nodeAddress.Hex(), "network-a", models.NodeStatusAvailable, 10)

	err := nodeStaked(ctx, db, &bindings.NodeStakingNodeStaked{
		NodeAddress:   nodeAddress,
		StakedBalance: big.NewInt(100),
	}, "network-b")
	if err != nil {
		t.Fatalf("nodeStaked should skip mismatched network without error: %v", err)
	}

	var node models.Node
	if err := db.First(&node, "address = ?", nodeAddress.Hex()).Error; err != nil {
		t.Fatalf("failed to load node: %v", err)
	}
	if node.StakeAmount.Int.Cmp(big.NewInt(10)) != 0 {
		t.Fatalf("expected stake amount to remain 10, got %s", node.StakeAmount.String())
	}
	if count := countEvents(t, db); count != 0 {
		t.Fatalf("expected no events, got %d", count)
	}
	if _, ok := globalMaxStaking.stakingMap[nodeAddress.Hex()]; ok {
		t.Fatal("expected max-staking cache to remain unchanged")
	}
}

func TestNodeStakedClearsMaxStakingWhenScoreStakeBecomesZero(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	seedTestNode(t, db, nodeAddress.Hex(), "network-a", models.NodeStatusAvailable, 10)
	UpdateMaxStaking(nodeAddress.Hex(), big.NewInt(10))

	err := nodeStaked(ctx, db, &bindings.NodeStakingNodeStaked{
		NodeAddress:   nodeAddress,
		StakedBalance: big.NewInt(0),
	}, "network-a")
	if err != nil {
		t.Fatalf("nodeStaked failed: %v", err)
	}

	var node models.Node
	if err := db.First(&node, "address = ?", nodeAddress.Hex()).Error; err != nil {
		t.Fatalf("failed to load node: %v", err)
	}
	if node.StakeAmount.Int.Sign() != 0 {
		t.Fatalf("expected stake amount to be zero, got %s", node.StakeAmount.String())
	}
	if got := globalMaxStaking.stakingMap[nodeAddress.Hex()]; got == nil || got.Sign() != 0 {
		t.Fatalf("expected max-staking cache entry to be zero, got %v", got)
	}
}

func TestDelegatorStakedProcessesPreviousNetworkUserState(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	delegatorAddress := common.HexToAddress("0x00000000000000000000000000000000000000BB")
	seedTestNode(t, db, nodeAddress.Hex(), "network-a", models.NodeStatusAvailable, 10)

	err := updateDelegatedStaking(ctx, db, &bindings.DelegatedStakingDelegatorStaked{
		DelegatorAddress: delegatorAddress,
		NodeAddress:      nodeAddress,
		Amount:           big.NewInt(15),
	}, "network-b")
	if err != nil {
		t.Fatalf("updateDelegatedStaking failed: %v", err)
	}

	var count int64
	if err := db.Model(&models.Delegation{}).Count(&count).Error; err != nil {
		t.Fatalf("failed to count delegations: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected one delegation row, got %d", count)
	}
	if amount := GetNodeTotalStakeAmount(nodeAddress.Hex(), "network-b"); amount.Cmp(big.NewInt(15)) != 0 {
		t.Fatalf("expected network-b delegation cache to be 15, got %s", amount.String())
	}
	if count := countEvents(t, db); count != 1 {
		t.Fatalf("expected one event, got %d", count)
	}
	if _, ok := globalMaxStaking.stakingMap[nodeAddress.Hex()]; ok {
		t.Fatal("expected max-staking cache to remain unchanged")
	}
}

func TestDelegatorStakedWithZeroShareAffectsEffectiveCache(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	delegatorAddress := common.HexToAddress("0x00000000000000000000000000000000000000BB")
	node := seedTestNode(t, db, nodeAddress.Hex(), "network-a", models.NodeStatusAvailable, 10)
	if err := db.Model(&node).Update("delegator_share", 0).Error; err != nil {
		t.Fatalf("failed to seed zero delegator share: %v", err)
	}

	err := updateDelegatedStaking(ctx, db, &bindings.DelegatedStakingDelegatorStaked{
		DelegatorAddress: delegatorAddress,
		NodeAddress:      nodeAddress,
		Amount:           big.NewInt(15),
	}, "network-a")
	if err != nil {
		t.Fatalf("updateDelegatedStaking failed: %v", err)
	}

	var delegation models.Delegation
	if err := db.First(&delegation, "delegator_address = ? AND node_address = ? AND network = ?", delegatorAddress.Hex(), nodeAddress.Hex(), "network-a").Error; err != nil {
		t.Fatalf("failed to load delegation: %v", err)
	}
	if delegation.Slashed || delegation.Amount.Int.Cmp(big.NewInt(15)) != 0 {
		t.Fatalf("expected stored delegation amount 15 and slashed=false, got amount=%s slashed=%v", delegation.Amount.String(), delegation.Slashed)
	}
	if amount := GetNodeTotalStakeAmount(nodeAddress.Hex(), "network-a"); amount.Cmp(big.NewInt(15)) != 0 {
		t.Fatalf("expected zero-share delegation to be cached as 15, got %s", amount.String())
	}
	if got := globalMaxStaking.stakingMap[nodeAddress.Hex()]; got == nil || got.Cmp(big.NewInt(25)) != 0 {
		t.Fatalf("expected max-staking cache entry to be total stake 25, got %v", got)
	}
}

func TestDelegatorUnstakedDeletesPreviousNetworkUserState(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	delegatorAddress := common.HexToAddress("0x00000000000000000000000000000000000000BB")
	seedTestNode(t, db, nodeAddress.Hex(), "network-b", models.NodeStatusAvailable, 10)
	if err := db.Create(&models.Delegation{
		DelegatorAddress: delegatorAddress.Hex(),
		NodeAddress:      nodeAddress.Hex(),
		Amount:           models.BigInt{Int: *big.NewInt(15)},
		Slashed:          false,
		Network:          "network-a",
	}).Error; err != nil {
		t.Fatalf("failed to seed delegation: %v", err)
	}
	UpdateDelegation(delegatorAddress.Hex(), nodeAddress.Hex(), big.NewInt(15), "network-a")

	err := unstakeDelegatedStaking(ctx, db, &bindings.DelegatedStakingDelegatorUnstaked{
		DelegatorAddress: delegatorAddress,
		NodeAddress:      nodeAddress,
		Amount:           big.NewInt(15),
	}, "network-a")
	if err != nil {
		t.Fatalf("unstakeDelegatedStaking failed: %v", err)
	}

	var count int64
	if err := db.Model(&models.Delegation{}).Where("delegator_address = ? AND node_address = ? AND network = ?", delegatorAddress.Hex(), nodeAddress.Hex(), "network-a").Count(&count).Error; err != nil {
		t.Fatalf("failed to count delegations: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected previous-network delegation to be deleted, got %d", count)
	}
	if amount := GetNodeTotalStakeAmount(nodeAddress.Hex(), "network-a"); amount.Sign() != 0 {
		t.Fatalf("expected network-a cache to be cleared, got %s", amount.String())
	}
	if count := countEvents(t, db); count != 1 {
		t.Fatalf("expected one event, got %d", count)
	}
}

func TestDelegatorUnstakedClearsMaxStakingWhenScoreStakeBecomesZero(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	delegatorAddress := common.HexToAddress("0x00000000000000000000000000000000000000BB")
	seedTestNode(t, db, nodeAddress.Hex(), "network-a", models.NodeStatusAvailable, 0)
	if err := db.Create(&models.Delegation{
		DelegatorAddress: delegatorAddress.Hex(),
		NodeAddress:      nodeAddress.Hex(),
		Amount:           models.BigInt{Int: *big.NewInt(15)},
		Slashed:          false,
		Network:          "network-a",
	}).Error; err != nil {
		t.Fatalf("failed to seed delegation: %v", err)
	}
	UpdateDelegation(delegatorAddress.Hex(), nodeAddress.Hex(), big.NewInt(15), "network-a")
	UpdateMaxStaking(nodeAddress.Hex(), big.NewInt(15))

	err := unstakeDelegatedStaking(ctx, db, &bindings.DelegatedStakingDelegatorUnstaked{
		DelegatorAddress: delegatorAddress,
		NodeAddress:      nodeAddress,
		Amount:           big.NewInt(15),
	}, "network-a")
	if err != nil {
		t.Fatalf("unstakeDelegatedStaking failed: %v", err)
	}

	if amount := GetNodeTotalStakeAmount(nodeAddress.Hex(), "network-a"); amount.Sign() != 0 {
		t.Fatalf("expected network-a cache to be cleared, got %s", amount.String())
	}
	if got := globalMaxStaking.stakingMap[nodeAddress.Hex()]; got == nil || got.Sign() != 0 {
		t.Fatalf("expected max-staking cache entry to be zero, got %v", got)
	}
}

func TestChangeNodeDelegatorShareSkipsMismatchedAndUnknownNodes(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	unknownAddress := common.HexToAddress("0x00000000000000000000000000000000000000CC")
	seedTestNode(t, db, nodeAddress.Hex(), "network-a", models.NodeStatusAvailable, 10)

	if err := changeNodeDelegatorShare(ctx, db, &bindings.DelegatedStakingNodeDelegatorShareChanged{
		NodeAddress: nodeAddress,
		Share:       0,
	}, "network-b"); err != nil {
		t.Fatalf("changeNodeDelegatorShare should skip mismatched network without error: %v", err)
	}
	if err := changeNodeDelegatorShare(ctx, db, &bindings.DelegatedStakingNodeDelegatorShareChanged{
		NodeAddress: unknownAddress,
		Share:       30,
	}, "network-a"); err != nil {
		t.Fatalf("changeNodeDelegatorShare should skip unknown node without error: %v", err)
	}

	var node models.Node
	if err := db.First(&node, "address = ?", nodeAddress.Hex()).Error; err != nil {
		t.Fatalf("failed to load node: %v", err)
	}
	if node.DelegatorShare != 20 {
		t.Fatalf("expected delegator share to remain 20, got %d", node.DelegatorShare)
	}
	if count := countEvents(t, db); count != 0 {
		t.Fatalf("expected no events, got %d", count)
	}
}

func TestChangeNodeDelegatorShareZeroKeepsEffectiveDelegation(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	delegatorAddress := common.HexToAddress("0x00000000000000000000000000000000000000BB")
	seedTestNode(t, db, nodeAddress.Hex(), "network-a", models.NodeStatusAvailable, 10)
	if err := db.Create(&models.Delegation{
		DelegatorAddress: delegatorAddress.Hex(),
		NodeAddress:      nodeAddress.Hex(),
		Amount:           models.BigInt{Int: *big.NewInt(15)},
		Slashed:          false,
		Network:          "network-a",
	}).Error; err != nil {
		t.Fatalf("failed to seed delegation: %v", err)
	}
	UpdateDelegation(delegatorAddress.Hex(), nodeAddress.Hex(), big.NewInt(15), "network-a")
	UpdateMaxStaking(nodeAddress.Hex(), big.NewInt(25))
	SetDelegatorShare(nodeAddress.Hex(), "network-a", 20)

	if err := changeNodeDelegatorShare(ctx, db, &bindings.DelegatedStakingNodeDelegatorShareChanged{
		NodeAddress: nodeAddress,
		Share:       0,
	}, "network-a"); err != nil {
		t.Fatalf("changeNodeDelegatorShare failed: %v", err)
	}

	var node models.Node
	if err := db.First(&node, "address = ? AND network = ?", nodeAddress.Hex(), "network-a").Error; err != nil {
		t.Fatalf("failed to load node: %v", err)
	}
	if node.DelegatorShare != 0 {
		t.Fatalf("expected delegator share to be 0, got %d", node.DelegatorShare)
	}
	if amount := GetNodeTotalStakeAmount(nodeAddress.Hex(), "network-a"); amount.Cmp(big.NewInt(15)) != 0 {
		t.Fatalf("expected delegation cache to remain 15, got %s", amount.String())
	}
	if share := GetDelegatorShare(nodeAddress.Hex(), "network-a"); share != 0 {
		t.Fatalf("expected delegator share cache to be 0, got %d", share)
	}
	if got := globalMaxStaking.stakingMap[nodeAddress.Hex()]; got == nil || got.Cmp(big.NewInt(25)) != 0 {
		t.Fatalf("expected max-staking cache entry to remain total stake 25, got %v", got)
	}
}

func TestDelegatorSlashedMarksMatchingNetworkDelegationForQuitNode(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	delegatorAddress := common.HexToAddress("0x00000000000000000000000000000000000000BB")
	seedTestNode(t, db, nodeAddress.Hex(), "network-a", models.NodeStatusQuit, 0)
	if err := db.Create(&models.DelegatedSlashJob{
		NodeAddress: nodeAddress.Hex(),
		Network:     "network-a",
		Status:      models.DelegatedSlashJobStatusCompleted,
	}).Error; err != nil {
		t.Fatalf("failed to seed completed delegated slash job: %v", err)
	}
	activeJob := models.DelegatedSlashJob{
		NodeAddress: nodeAddress.Hex(),
		Network:     "network-a",
		Status:      models.DelegatedSlashJobStatusProcessing,
	}
	if err := db.Create(&activeJob).Error; err != nil {
		t.Fatalf("failed to seed active delegated slash job: %v", err)
	}
	if err := db.Create(&models.Delegation{
		DelegatorAddress: delegatorAddress.Hex(),
		NodeAddress:      nodeAddress.Hex(),
		Amount:           models.BigInt{Int: *big.NewInt(15)},
		Slashed:          false,
		Network:          "network-a",
	}).Error; err != nil {
		t.Fatalf("failed to seed delegation: %v", err)
	}
	UpdateDelegation(delegatorAddress.Hex(), nodeAddress.Hex(), big.NewInt(15), "network-a")

	if err := slashDelegatedStaking(ctx, db, &bindings.DelegatedStakingDelegatorSlashed{
		DelegatorAddress: delegatorAddress,
		NodeAddress:      nodeAddress,
		Amount:           big.NewInt(15),
		Raw: types.Log{
			TxHash:      common.HexToHash("0x01"),
			BlockNumber: 100,
			Index:       2,
		},
	}, "network-a"); err != nil {
		t.Fatalf("slashDelegatedStaking should process matching quit node: %v", err)
	}

	var delegation models.Delegation
	if err := db.First(&delegation, "delegator_address = ? AND node_address = ? AND network = ?", delegatorAddress.Hex(), nodeAddress.Hex(), "network-a").Error; err != nil {
		t.Fatalf("failed to load delegation: %v", err)
	}
	if !delegation.Slashed || delegation.Amount.Int.Cmp(big.NewInt(15)) != 0 {
		t.Fatalf("expected matching-network delegation to be marked slashed with amount 15, got amount=%s slashed=%v", delegation.Amount.String(), delegation.Slashed)
	}
	if amount := GetNodeTotalStakeAmount(nodeAddress.Hex(), "network-a"); amount.Sign() != 0 {
		t.Fatalf("expected delegation cache to be cleared, got %s", amount.String())
	}
	var auditCount int64
	if err := db.Model(&models.DelegatedStakingSlashRecord{}).Count(&auditCount).Error; err != nil {
		t.Fatalf("failed to count slash audits: %v", err)
	}
	if auditCount != 1 {
		t.Fatalf("expected one slash audit, got %d", auditCount)
	}
	var audit models.DelegatedStakingSlashRecord
	if err := db.First(&audit).Error; err != nil {
		t.Fatalf("failed to load slash audit: %v", err)
	}
	if !audit.SlashJobID.Valid || audit.SlashJobID.Int64 != int64(activeJob.ID) {
		t.Fatalf("expected slash audit to use active job id %d, got valid=%v id=%d", activeJob.ID, audit.SlashJobID.Valid, audit.SlashJobID.Int64)
	}
	if count := countEvents(t, db); count != 1 {
		t.Fatalf("expected one relay event, got %d", count)
	}
}

func TestSetNodeStatusJoinRebuildsDelegationsFromChain(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	delegatorAddress := common.HexToAddress("0x00000000000000000000000000000000000000BB")
	staleDelegatorAddress := common.HexToAddress("0x00000000000000000000000000000000000000CC")
	node := seedTestNode(t, db, nodeAddress.Hex(), "network-b", models.NodeStatusQuit, 10)
	if err := db.Create(&models.Delegation{
		DelegatorAddress: staleDelegatorAddress.Hex(),
		NodeAddress:      nodeAddress.Hex(),
		Amount:           models.BigInt{Int: *big.NewInt(99)},
		Slashed:          false,
		Network:          "network-b",
	}).Error; err != nil {
		t.Fatalf("failed to seed stale delegation: %v", err)
	}
	UpdateDelegation(staleDelegatorAddress.Hex(), nodeAddress.Hex(), big.NewInt(99), "network-b")
	globalNodeVestingStakeCache.set(nodeAddress.Hex(), []models.VestingRecord{
		{
			Address:        nodeAddress.Hex(),
			TotalAmount:    models.BigInt{Int: *big.NewInt(90)},
			ReleasedAmount: models.BigInt{Int: *big.NewInt(0)},
			StartTime:      time.Now().UTC().Add(24 * time.Hour),
			DurationDays:   10,
			Type:           models.VestingTypeNode,
			Status:         models.VestingStatusActive,
			Slashed:        false,
		},
	})

	originalGetStakingInfo := getStakingInfo
	originalGetNodeDelegatorShare := getNodeDelegatorShare
	originalGetNodeStakingInfos := getNodeStakingInfos
	t.Cleanup(func() {
		getStakingInfo = originalGetStakingInfo
		getNodeDelegatorShare = originalGetNodeDelegatorShare
		getNodeStakingInfos = originalGetNodeStakingInfos
	})
	getStakingInfo = func(ctx context.Context, address common.Address, network string) (bindings.NodeStakingStakingInfo, error) {
		if address != nodeAddress || network != "network-b" {
			t.Fatalf("unexpected staking info query: %s %s", address.Hex(), network)
		}
		return bindings.NodeStakingStakingInfo{
			Status:        1,
			StakedBalance: big.NewInt(10),
		}, nil
	}
	getNodeDelegatorShare = func(ctx context.Context, address common.Address, network string) (uint8, error) {
		if address != nodeAddress || network != "network-b" {
			t.Fatalf("unexpected delegator share query: %s %s", address.Hex(), network)
		}
		return 35, nil
	}
	getNodeStakingInfos = func(ctx context.Context, address common.Address, network string) ([]common.Address, []*big.Int, error) {
		if address != nodeAddress || network != "network-b" {
			t.Fatalf("unexpected delegation query: %s %s", address.Hex(), network)
		}
		return []common.Address{delegatorAddress}, []*big.Int{big.NewInt(12)}, nil
	}

	if err := SetNodeStatusJoin(ctx, db, &node, []models.ModelFile{testModelFile(t, "model-a", "rev-a")}); err != nil {
		t.Fatalf("SetNodeStatusJoin failed: %v", err)
	}

	var staleCount int64
	if err := db.Model(&models.Delegation{}).Where("delegator_address = ? AND node_address = ? AND network = ?", staleDelegatorAddress.Hex(), nodeAddress.Hex(), "network-b").Count(&staleCount).Error; err != nil {
		t.Fatalf("failed to count stale delegations: %v", err)
	}
	if staleCount != 0 {
		t.Fatalf("expected stale delegation to be deleted, got %d", staleCount)
	}
	var current models.Delegation
	if err := db.First(&current, "delegator_address = ? AND node_address = ? AND network = ?", delegatorAddress.Hex(), nodeAddress.Hex(), "network-b").Error; err != nil {
		t.Fatalf("failed to load current delegation: %v", err)
	}
	if current.Slashed || current.Amount.Int.Cmp(big.NewInt(12)) != 0 {
		t.Fatalf("expected current delegation amount 12 and slashed=false, got amount=%s slashed=%v", current.Amount.String(), current.Slashed)
	}
	if amount := GetNodeTotalStakeAmount(nodeAddress.Hex(), "network-b"); amount.Cmp(big.NewInt(12)) != 0 {
		t.Fatalf("expected delegation cache to be rebuilt to 12, got %s", amount.String())
	}
	if share := GetDelegatorShare(nodeAddress.Hex(), "network-b"); share != 35 {
		t.Fatalf("expected delegator share cache to be 35, got %d", share)
	}
	var networkNodeData models.NetworkNodeData
	if err := db.First(&networkNodeData, "address = ?", nodeAddress.Hex()).Error; err != nil {
		t.Fatalf("failed to load network node data: %v", err)
	}
	if networkNodeData.Staking.Int.Cmp(big.NewInt(22)) != 0 {
		t.Fatalf("expected network node staking to be 22, got %s", networkNodeData.Staking.String())
	}
	if got := globalMaxStaking.stakingMap[nodeAddress.Hex()]; got == nil || got.Cmp(big.NewInt(22)) != 0 {
		t.Fatalf("expected max-staking cache entry to be 22, got %v", got)
	}
}

func TestSetNodeStatusJoinWithZeroShareKeepsDelegationsInEffectiveCache(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000AA")
	delegatorAddress := common.HexToAddress("0x00000000000000000000000000000000000000BB")
	node := seedTestNode(t, db, nodeAddress.Hex(), "network-b", models.NodeStatusQuit, 10)

	originalGetStakingInfo := getStakingInfo
	originalGetNodeDelegatorShare := getNodeDelegatorShare
	originalGetNodeStakingInfos := getNodeStakingInfos
	t.Cleanup(func() {
		getStakingInfo = originalGetStakingInfo
		getNodeDelegatorShare = originalGetNodeDelegatorShare
		getNodeStakingInfos = originalGetNodeStakingInfos
	})
	getStakingInfo = func(ctx context.Context, address common.Address, network string) (bindings.NodeStakingStakingInfo, error) {
		if address != nodeAddress || network != "network-b" {
			t.Fatalf("unexpected staking info query: %s %s", address.Hex(), network)
		}
		return bindings.NodeStakingStakingInfo{
			Status:        1,
			StakedBalance: big.NewInt(10),
		}, nil
	}
	getNodeDelegatorShare = func(ctx context.Context, address common.Address, network string) (uint8, error) {
		if address != nodeAddress || network != "network-b" {
			t.Fatalf("unexpected delegator share query: %s %s", address.Hex(), network)
		}
		return 0, nil
	}
	getNodeStakingInfos = func(ctx context.Context, address common.Address, network string) ([]common.Address, []*big.Int, error) {
		if address != nodeAddress || network != "network-b" {
			t.Fatalf("unexpected delegation query: %s %s", address.Hex(), network)
		}
		return []common.Address{delegatorAddress}, []*big.Int{big.NewInt(12)}, nil
	}

	if err := SetNodeStatusJoin(ctx, db, &node, []models.ModelFile{testModelFile(t, "model-a", "rev-a")}); err != nil {
		t.Fatalf("SetNodeStatusJoin failed: %v", err)
	}

	var delegation models.Delegation
	if err := db.First(&delegation, "delegator_address = ? AND node_address = ? AND network = ?", delegatorAddress.Hex(), nodeAddress.Hex(), "network-b").Error; err != nil {
		t.Fatalf("failed to load delegation: %v", err)
	}
	if delegation.Slashed || delegation.Amount.Int.Cmp(big.NewInt(12)) != 0 {
		t.Fatalf("expected stored delegation amount 12 and slashed=false, got amount=%s slashed=%v", delegation.Amount.String(), delegation.Slashed)
	}
	if amount := GetNodeTotalStakeAmount(nodeAddress.Hex(), "network-b"); amount.Cmp(big.NewInt(12)) != 0 {
		t.Fatalf("expected zero-share delegation to be cached as 12, got %s", amount.String())
	}
	if share := GetDelegatorShare(nodeAddress.Hex(), "network-b"); share != 0 {
		t.Fatalf("expected delegator share cache to be 0, got %d", share)
	}
	var networkNodeData models.NetworkNodeData
	if err := db.First(&networkNodeData, "address = ?", nodeAddress.Hex()).Error; err != nil {
		t.Fatalf("failed to load network node data: %v", err)
	}
	if networkNodeData.Staking.Int.Cmp(big.NewInt(22)) != 0 {
		t.Fatalf("expected network node staking to be 22, got %s", networkNodeData.Staking.String())
	}
	if got := globalMaxStaking.stakingMap[nodeAddress.Hex()]; got == nil || got.Cmp(big.NewInt(22)) != 0 {
		t.Fatalf("expected max-staking cache entry to be 22, got %v", got)
	}
}

func TestSetNodeStatusJoinUsesChainStakedBalance(t *testing.T) {
	ctx := context.Background()
	db := setupBlockchainProcessorTestDB(t)
	if err := db.AutoMigrate(&models.DelegatedStakingNodeListSnapshot{}); err != nil {
		t.Fatalf("migrate delegated staking node list snapshots: %v", err)
	}
	nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000EE")
	node := seedTestNode(t, db, nodeAddress.Hex(), "network-b", models.NodeStatusQuit, 10)

	originalGetStakingInfo := getStakingInfo
	originalGetNodeDelegatorShare := getNodeDelegatorShare
	originalGetNodeStakingInfos := getNodeStakingInfos
	t.Cleanup(func() {
		getStakingInfo = originalGetStakingInfo
		getNodeDelegatorShare = originalGetNodeDelegatorShare
		getNodeStakingInfos = originalGetNodeStakingInfos
	})
	getStakingInfo = func(ctx context.Context, address common.Address, network string) (bindings.NodeStakingStakingInfo, error) {
		return bindings.NodeStakingStakingInfo{Status: 1, StakedBalance: big.NewInt(500)}, nil
	}
	getNodeDelegatorShare = func(ctx context.Context, address common.Address, network string) (uint8, error) {
		return 0, nil
	}
	getNodeStakingInfos = func(ctx context.Context, address common.Address, network string) ([]common.Address, []*big.Int, error) {
		return nil, nil, nil
	}

	if err := SetNodeStatusJoin(ctx, db, &node, []models.ModelFile{testModelFile(t, "model-a", "rev-a")}); err != nil {
		t.Fatalf("SetNodeStatusJoin failed: %v", err)
	}
	if node.StakeAmount.Int.Cmp(big.NewInt(500)) != 0 {
		t.Fatalf("node stake = %s, want chain staked balance 500", node.StakeAmount.String())
	}
}

func TestSetNodeStatusJoinRejectsNodeNotStakedOnChain(t *testing.T) {
	testCases := []struct {
		name        string
		stakingInfo bindings.NodeStakingStakingInfo
	}{
		{
			name:        "unstaked",
			stakingInfo: bindings.NodeStakingStakingInfo{Status: 0, StakedBalance: big.NewInt(0)},
		},
		{
			name:        "staked status with zero balance",
			stakingInfo: bindings.NodeStakingStakingInfo{Status: 1, StakedBalance: big.NewInt(0)},
		},
		{
			name:        "pending unstaked",
			stakingInfo: bindings.NodeStakingStakingInfo{Status: 2, StakedBalance: big.NewInt(500)},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db := setupBlockchainProcessorTestDB(t)
			nodeAddress := common.HexToAddress("0x00000000000000000000000000000000000000EE")
			node := seedTestNode(t, db, nodeAddress.Hex(), "network-b", models.NodeStatusQuit, 10)

			originalGetStakingInfo := getStakingInfo
			t.Cleanup(func() {
				getStakingInfo = originalGetStakingInfo
			})
			getStakingInfo = func(ctx context.Context, address common.Address, network string) (bindings.NodeStakingStakingInfo, error) {
				return tc.stakingInfo, nil
			}

			err := SetNodeStatusJoin(ctx, db, &node, []models.ModelFile{testModelFile(t, "model-a", "rev-a")})
			if !errors.Is(err, ErrNodeNotStaked) {
				t.Fatalf("SetNodeStatusJoin error = %v, want ErrNodeNotStaked", err)
			}

			var stored models.Node
			if err := db.First(&stored, "address = ?", nodeAddress.Hex()).Error; err != nil {
				t.Fatalf("failed to load node: %v", err)
			}
			if stored.Status != models.NodeStatusQuit {
				t.Fatalf("node status = %d, want quit when join is rejected", stored.Status)
			}
		})
	}
}
