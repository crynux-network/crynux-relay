package inference_tasks

import (
	"crynux_relay/api/v1/validate"
	"crynux_relay/models"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
)

func TestReportTaskErrorInputJSONCompatibility(t *testing.T) {
	input := ReportTaskErrorInput{
		TaskIDCommitment: "0xabc",
		TaskError:        models.TaskErrorParametersValidationFailed,
	}
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), `"error_message"`) {
		t.Fatalf("empty error_message must be omitted from signed input: %s", payload)
	}

	input.ErrorMessage = "pipeline does not support strength"
	payload, err = json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"error_message":"pipeline does not support strength"`) {
		t.Fatalf("non-empty error_message must be included in signed input: %s", payload)
	}
}

func TestReportTaskErrorLegacySignatureWithoutErrorMessage(t *testing.T) {
	priv, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	// Legacy Node signed payload: only task_id_commitment and task_error.
	legacy := map[string]interface{}{
		"task_error":         float64(models.TaskErrorParametersValidationFailed),
		"task_id_commitment": "0xlegacy",
	}
	legacyBytes, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	timestamp := time.Now().Unix()
	hash := crypto.Keccak256Hash(append(legacyBytes, []byte(strconv.FormatInt(timestamp, 10))...))
	sig, err := crypto.Sign(hash.Bytes(), priv)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	signature := "0x" + hex.EncodeToString(sig)

	// Relay binds missing error_message as empty and must omit it when verifying.
	input := ReportTaskErrorInput{
		TaskIDCommitment: "0xlegacy",
		TaskError:        models.TaskErrorParametersValidationFailed,
		ErrorMessage:     "",
	}
	match, address, err := validate.ValidateSignature(input, timestamp, signature)
	if err != nil {
		t.Fatalf("validate signature: %v", err)
	}
	if !match {
		t.Fatal("legacy signature without error_message must verify")
	}
	want := crypto.PubkeyToAddress(priv.PublicKey).Hex()
	if !strings.EqualFold(address, want) {
		t.Fatalf("signer address = %s, want %s", address, want)
	}
}

func TestReportTaskErrorSignatureWithErrorMessage(t *testing.T) {
	priv, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	input := ReportTaskErrorInput{
		TaskIDCommitment: "0xnew",
		TaskError:        models.TaskErrorParametersValidationFailed,
		ErrorMessage:     "Tokenizer is incompatible with structured generation.",
	}
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var canonical interface{}
	if err := json.Unmarshal(payload, &canonical); err != nil {
		t.Fatal(err)
	}
	canonicalBytes, err := json.Marshal(canonical)
	if err != nil {
		t.Fatal(err)
	}
	timestamp := time.Now().Unix()
	hash := crypto.Keccak256Hash(append(canonicalBytes, []byte(strconv.FormatInt(timestamp, 10))...))
	sig, err := crypto.Sign(hash.Bytes(), priv)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	signature := "0x" + hex.EncodeToString(sig)

	match, _, err := validate.ValidateSignature(input, timestamp, signature)
	if err != nil {
		t.Fatalf("validate signature: %v", err)
	}
	if !match {
		t.Fatal("signature with error_message must verify")
	}
}
