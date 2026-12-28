package inference_tasks

import (
	"net/http/httptest"
	"strings"
	"testing"

	"crynux_relay/config"
	"crynux_relay/models"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/gin-gonic/gin"
)

func TestTimeoutReasonsInCreatorStatus(t *testing.T) {
	initCreateTaskAPITest(t, "http://localhost/schema.json", "http://localhost")
	key, err := crypto.HexToECDSA(createTaskTestPrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	creator := crypto.PubkeyToAddress(key.PublicKey).Hex()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("GET", "/", nil)
	batch := BatchStatusInputWithSignature{}
	reasons := []models.TaskAbortReason{models.TaskAbortQueueTimeout, models.TaskAbortExecutionTimeout}
	for i, reason := range reasons {
		id := "0x" + strings.Repeat(string(rune('a'+i)), 64)
		task := models.InferenceTask{
			TaskIDCommitment: id, TaskArgs: "{}", Creator: creator,
			Status: models.TaskEndAborted, AbortReason: reason,
			RequiredModelFileHashes: make([]byte, 32), RequiredModelFileSourceHashes: []byte{},
			RequestedModelCacheHash: []byte{}, QuantizationConfigHash: make([]byte, 32),
		}
		if err := config.GetDB().Create(&task).Error; err != nil {
			t.Fatal(err)
		}
		input := GetTaskInputWithSignature{GetTaskInput: GetTaskInput{TaskIDCommitment: id}}
		input.Timestamp, input.Signature = signCanonicalPayload(t, input.GetTaskInput)
		resp, err := GetTaskById(ctx, &input)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Data.Status != models.TaskEndAborted || resp.Data.AbortReason != reason {
			t.Fatalf("single: got status %d reason %d, want aborted with %d", resp.Data.Status, resp.Data.AbortReason, reason)
		}
		batch.TaskIDCommitments = append(batch.TaskIDCommitments, id)
	}
	ctx.Request = httptest.NewRequest("POST", "/v1/inference_tasks/batch/status", nil)
	batch.Timestamp, batch.Signature = signCanonicalPayload(t, batch.BatchStatusInput)
	resp, err := GetTaskBatchStatus(ctx, &batch)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Data) != len(reasons) {
		t.Fatalf("got %d results, want %d", len(resp.Data), len(reasons))
	}
	for i, item := range resp.Data {
		if !item.Found || item.Status != models.TaskEndAborted || item.AbortReason != reasons[i] {
			t.Fatalf("batch item %d: got %+v, want aborted with %d", i, item, reasons[i])
		}
	}
}
