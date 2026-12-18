package nodes

import (
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"crynux_relay/api/v2/response"
	"crynux_relay/config"
	"crynux_relay/models"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/gin-gonic/gin"
	"github.com/loopfz/gadgeto/tonic"
)

func TestNodeTaskPoll(t *testing.T) {
	initNodeCapabilitiesAPITest(t)
	db := config.GetDB()
	if err := db.AutoMigrate(&models.InferenceTask{}); err != nil {
		t.Fatal(err)
	}
	// Last-seen write throttling is keyed by address across database resets.
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	address := crypto.PubkeyToAddress(key.PublicKey).Hex()
	node := models.Node{Address: address, Network: "base"}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	current := "0x" + strings.Repeat("01", 32)
	old := "0x" + strings.Repeat("02", 32)
	other := "0x" + strings.Repeat("03", 32)
	for _, task := range []models.InferenceTask{
		{TaskIDCommitment: current, SelectedNode: address, Status: models.TaskScoreReady},
		{TaskIDCommitment: old, SelectedNode: address, Status: models.TaskEndSuccess},
		{TaskIDCommitment: other, SelectedNode: "other", Status: models.TaskStarted},
	} {
		task.RequiredModelFileHashes = []byte{1}
		task.RequiredModelFileSourceHashes = []byte{1}
		task.RequestedModelCacheHash = make([]byte, 32)
		task.QuantizationConfigHash = make([]byte, 32)
		if err := db.Create(&task).Error; err != nil {
			t.Fatal(err)
		}
	}
	tonic.SetErrorHook(response.TonicErrorResponse)
	router := gin.New()
	router.GET("/v2/node/:address/task", tonic.Handler(GetNodeTask, 200))
	poll := func(id, signedID string, want int) map[string]interface{} {
		t.Helper()
		input := map[string]string{"address": address, "action": "get_node_task"}
		if signedID != "" {
			input["task_id_commitment"] = signedID
		}
		ts, sig := signNodeTestInputWithKey(t, input, key)
		url := "/v2/node/" + address + "/task?timestamp=" + strconv.FormatInt(ts, 10) + "&signature=" + sig
		if id != "" {
			url += "&task_id_commitment=" + id
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
		if rec.Code != want {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		var body struct{ Data map[string]interface{} }
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Data
	}
	if d := poll("", "", 200); len(d) != 2 || d["task_id_commitment"] != nil || d["status"] != nil {
		t.Fatalf("idle: %v", d)
	}
	if err := db.First(&node, node.ID).Error; err != nil || !node.LastSeenTime.Valid {
		t.Fatalf("last seen not updated: %v", err)
	}
	if err := db.Model(&node).Update("current_task_id_commitment", current).Error; err != nil {
		t.Fatal(err)
	}
	if d := poll("", "", 200); len(d) != 2 || d["task_id_commitment"] != current || d["status"] != float64(models.TaskScoreReady) {
		t.Fatalf("current: %v", d)
	}
	if d := poll(old, old, 200); len(d) != 2 || d["task_id_commitment"] != old || d["status"] != float64(models.TaskEndSuccess) {
		t.Fatalf("old: %v", d)
	}
	poll(other, other, 400)
	poll(old, "", 400)
	if d := poll("missing", "missing", 400); d["message"] != "Task not found" {
		t.Fatalf("missing: %v", d)
	}
	var count int64
	if err := db.Model(&models.InferenceTask{}).Where("delivered_time IS NOT NULL").Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("unexpected deliveries: %d, %v", count, err)
	}
}
