package nodes

import (
	"context"
	"errors"
	"time"

	"crynux_relay/api/v2/response"
	"crynux_relay/api/v2/validate"
	"crynux_relay/config"
	"crynux_relay/models"
	"crynux_relay/service"

	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

type NodeTaskInput struct {
	Address          string `path:"address" json:"address" validate:"required"`
	TaskIDCommitment string `query:"task_id_commitment" json:"task_id_commitment,omitempty"`
}

type SignedNodeTaskInput struct {
	NodeTaskInput
	Timestamp int64  `query:"timestamp" json:"timestamp" validate:"required"`
	Signature string `query:"signature" json:"signature" validate:"required"`
}

func (in NodeTaskInput) signingData() interface{} {
	return struct {
		NodeTaskInput
		Action string `json:"action"`
	}{in, "get_node_task"}
}

type NodeTask struct {
	TaskIDCommitment *string            `json:"task_id_commitment"`
	Status           *models.TaskStatus `json:"status"`
}

type NodeTaskResponse struct {
	response.Response
	Data NodeTask `json:"data"`
}

func GetNodeTask(c *gin.Context, in *SignedNodeTaskInput) (*NodeTaskResponse, error) {
	match, address, err := validate.ValidateSignature(in.signingData(), in.Timestamp, in.Signature)
	if err != nil || !match || address != in.Address {
		return nil, response.NewValidationErrorResponse("signature", "Invalid signature")
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	db := config.GetDB().WithContext(ctx)
	resp := &NodeTaskResponse{}
	if in.TaskIDCommitment != "" {
		var task models.InferenceTask
		err = db.Select("task_id_commitment", "status", "selected_node").Where("task_id_commitment = ?", in.TaskIDCommitment).Take(&task).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, response.NewValidationErrorResponse("task_id_commitment", "Task not found")
		}
		if err != nil {
			return nil, response.NewExceptionResponse(err)
		}
		if task.SelectedNode != address {
			return nil, response.NewValidationErrorResponse("signature", "Signer not allowed")
		}
		resp.Data = NodeTask{TaskIDCommitment: &task.TaskIDCommitment, Status: &task.Status}
		return resp, nil
	}

	// Read the pointer and status in one snapshot, including idle nodes.
	err = db.Model(&models.Node{}).
		Select("nodes.current_task_id_commitment AS task_id_commitment, t.status").
		Joins("LEFT JOIN inference_tasks t ON t.task_id_commitment = nodes.current_task_id_commitment AND t.selected_node = nodes.address AND t.deleted_at IS NULL").
		Where("nodes.address = ?", address).Take(&resp.Data).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return resp, nil
	}
	if err != nil {
		return nil, response.NewExceptionResponse(err)
	}
	if resp.Data.TaskIDCommitment != nil && resp.Data.Status == nil {
		return nil, response.NewExceptionResponse(errors.New("current task unavailable"))
	}
	if err := service.TouchNodeLastSeen(c.Request.Context(), config.GetDB(), address); err != nil {
		log.Errorf("GetNodeTask: failed to touch node last seen, node: %s, error: %v", address, err)
	}
	return resp, nil
}
