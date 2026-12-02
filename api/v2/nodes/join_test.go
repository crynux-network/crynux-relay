package nodes

import (
	"context"
	"crynux_relay/api/v2/response"
	"crynux_relay/blockchain/bindings"
	"crynux_relay/config"
	"crynux_relay/models"
	"crynux_relay/service"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func signedNodeJoinInput(t *testing.T, staking int64) *NodeJoinInputWithSignature {
	t.Helper()
	input := NodeJoinInput{
		Network:    "base",
		Address:    testNodeAddress(t),
		GPUName:    "RTX 4090+docker",
		GPUVram:    24,
		Version:    "2.1.0",
		ModelFiles: []models.ModelFileEntry{testModelFileEntry("rev-1")},
		Staking:    models.BigInt{Int: *big.NewInt(staking)},
	}
	timestamp, signature := signNodeTestInput(t, input)
	return &NodeJoinInputWithSignature{
		NodeJoinInput: input,
		Timestamp:     timestamp,
		Signature:     signature,
	}
}

func initNodeJoinAPITest(t *testing.T, stakingInfo bindings.NodeStakingStakingInfo) {
	t.Helper()
	initNodeCapabilitiesAPITest(t)
	if err := config.GetDB().AutoMigrate(
		&models.Delegation{},
		&models.Event{},
		&models.DelegatedSlashJob{},
		&models.VestingRecord{},
		&models.DelegatedStakingNodeListSnapshot{},
	); err != nil {
		t.Fatalf("failed to migrate node join tables: %v", err)
	}
	if err := config.GetDB().Exec("CREATE UNIQUE INDEX idx_network_node_data_address_test ON network_node_data(address)").Error; err != nil {
		t.Fatalf("failed to create network node data address index: %v", err)
	}
	config.GetConfig().Blockchains = map[string]config.SystemBlockchainConfig{"base": {}}
	if err := service.InitDelegationCaches(context.Background(), config.GetDB()); err != nil {
		t.Fatalf("failed to init delegation caches: %v", err)
	}
	if err := service.InitDelegatorShareCache(context.Background(), config.GetDB()); err != nil {
		t.Fatalf("failed to init delegator share cache: %v", err)
	}
	restore := service.SetNodeJoinChainReadersForTest(
		func(ctx context.Context, address common.Address, network string) (bindings.NodeStakingStakingInfo, error) {
			return stakingInfo, nil
		},
		func(ctx context.Context, address common.Address, network string) (uint8, error) {
			return 0, nil
		},
		func(ctx context.Context, address common.Address, network string) ([]common.Address, []*big.Int, error) {
			return nil, nil, nil
		},
	)
	t.Cleanup(restore)
}

func TestNodeJoinRejectsNodeNotStakedOnChain(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testCases := []struct {
		name        string
		stakingInfo bindings.NodeStakingStakingInfo
	}{
		{name: "unstaked", stakingInfo: bindings.NodeStakingStakingInfo{Status: 0, StakedBalance: big.NewInt(0)}},
		{name: "staked status with zero balance", stakingInfo: bindings.NodeStakingStakingInfo{Status: 1, StakedBalance: big.NewInt(0)}},
		{name: "pending unstaked", stakingInfo: bindings.NodeStakingStakingInfo{Status: 2, StakedBalance: big.NewInt(500)}},
	}
	for _, tc := range testCases {
		stakingInfo := tc.stakingInfo
		t.Run(tc.name, func(t *testing.T) {
			initNodeJoinAPITest(t, stakingInfo)

			input := signedNodeJoinInput(t, 400)
			c := newNodeCapabilitiesTestContext(input.Address)
			_, err := NodeJoin(c, input)

			var validationErr *response.ValidationErrorResponse
			if !errors.As(err, &validationErr) {
				t.Fatalf("NodeJoin error = %v, want validation error", err)
			}
			if validationErr.Data.FieldName != "address" || validationErr.Data.Message != "Node is not staked on chain" {
				t.Fatalf("validation error = %s: %s, want address: Node is not staked on chain", validationErr.Data.FieldName, validationErr.Data.Message)
			}
			if _, err := models.GetNodeByAddress(c.Request.Context(), config.GetDB(), input.Address); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatalf("expected no node row after rejected join, got err %v", err)
			}
		})
	}
}

func TestNodeJoinStoresChainStakedBalanceIgnoringRequestStaking(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initNodeJoinAPITest(t, bindings.NodeStakingStakingInfo{Status: 1, StakedBalance: big.NewInt(500)})

	input := signedNodeJoinInput(t, 400)
	c := newNodeCapabilitiesTestContext(input.Address)
	if _, err := NodeJoin(c, input); err != nil {
		t.Fatalf("NodeJoin failed: %v", err)
	}

	node, err := models.GetNodeByAddress(c.Request.Context(), config.GetDB(), input.Address)
	if err != nil {
		t.Fatalf("failed to load joined node: %v", err)
	}
	if node.Status != models.NodeStatusAvailable {
		t.Fatalf("node status = %d, want available", node.Status)
	}
	if node.StakeAmount.Int.Cmp(big.NewInt(500)) != 0 {
		t.Fatalf("node stake = %s, want chain staked balance 500", node.StakeAmount.String())
	}
}
