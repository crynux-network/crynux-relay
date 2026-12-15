package inference_tasks

import (
	"crynux_relay/api/v1/response"
	"crynux_relay/api/v1/validate"
	"crynux_relay/config"
	"crynux_relay/models"
	"crynux_relay/service"
	"crypto/rand"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

type TaskInput struct {
	TaskIDCommitment string          `path:"task_id_commitment" json:"task_id_commitment" description:"Task id commitment" validate:"required"`
	TaskArgs         string          `form:"task_args" json:"task_args" description:"Task arguments" validate:"required"`
	TaskType         models.TaskType `form:"task_type" json:"task_type" description:"Task type"`
	Nonce            string          `form:"nonce" json:"nonce" description:"nonce" validate:"required"`
	MinVram          *uint64         `form:"min_vram" json:"min_vram" description:"min vram"`
	RequiredGPU      *string         `form:"required_gpu" json:"required_gpu" description:"required gpu name"`
	RequiredGPUVram  *uint64         `form:"required_gpu_vram" json:"required_gpu_vram" description:"required gpu vram"`
	TaskFee          models.BigInt   `form:"task_fee" json:"task_fee" description:"task fee, in unit wei" validate:"required"`
	Timeout          uint64          `form:"timeout" json:"timeout,omitempty" description:"timeout, in seconds"`
	QueueTimeout     *uint64         `form:"queue_timeout" json:"queue_timeout,omitempty" description:"queue wait timeout, in seconds"`
}

// modelRequirementsErrorResponse maps a model requirement error to its response.
func modelRequirementsErrorResponse(err error) error {
	switch {
	case errors.Is(err, service.ErrInvalidTaskModelArgs), errors.Is(err, service.ErrInvalidBaseModel):
		return response.NewValidationErrorResponse("task_args", err.Error())
	}
	return response.NewExceptionResponse(err)
}

type TaskInputWithSignature struct {
	TaskInput
	Timestamp int64  `form:"timestamp" json:"timestamp" description:"Signature timestamp" validate:"required"`
	Signature string `form:"signature" json:"signature" description:"Signature" validate:"required"`
}

func CreateTask(c *gin.Context, in *TaskInputWithSignature) (*TaskResponse, error) {
	match, address, err := validate.ValidateSignature(in.TaskInput, in.Timestamp, in.Signature)

	if err != nil || !match {

		if err != nil {
			log.Debugln("error in sig validate: " + err.Error())
		}

		validationErr := response.NewValidationErrorResponse("signature", "Invalid signature")
		return nil, validationErr
	}

	if in.RequiredGPU != nil {
		normalizedRequiredGPU := models.NormalizeGPUName(*in.RequiredGPU)
		in.RequiredGPU = &normalizedRequiredGPU
	}

	if config.GetConfig().Task.Whitelist.TaskWhitelistEnabled {
		allowed, err := service.IsTaskCreatorWhitelisted(c.Request.Context(), config.GetDB(), address)
		if err != nil {
			if errors.Is(err, service.ErrInvalidTaskWhitelistAddress) {
				return nil, response.NewValidationErrorResponse("address", "Invalid address")
			}
			return nil, response.NewExceptionResponse(err)
		}
		if !allowed {
			return nil, response.NewValidationErrorResponse("address", "Signer not allowed")
		}
	}

	if !models.IsSupportedTaskType(in.TaskType) {
		return nil, response.NewValidationErrorResponse("task_type", "Unsupported task type")
	}

	requiredGPU := ""
	if in.RequiredGPU != nil {
		requiredGPU = *in.RequiredGPU
	}
	if err := service.ValidateRequiredGPUPlatform(in.TaskType, false, requiredGPU); err != nil {
		return nil, response.NewValidationErrorResponse("required_gpu", err.Error())
	}

	validationErr, err := models.ValidateTaskArgsJsonStr(in.TaskArgs, in.TaskType)
	if err != nil {
		return nil, response.NewExceptionResponse(err)
	}
	if validationErr != nil {
		return nil, response.NewValidationErrorResponse("task_args", validationErr.Error())
	}
	if in.TaskType == models.TaskTypeSDFTLora && in.Timeout == 0 {
		return nil, response.NewValidationErrorResponse("timeout", "Timeout is required for fine-tune tasks")
	}
	queueTimeout, err := service.ResolveQueueTimeout(in.TaskType, in.QueueTimeout)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrQueueTimeoutNotAllowed):
			return nil, response.NewValidationErrorResponse("queue_timeout", "queue_timeout is only supported for ordinary SD, LLM, and video tasks")
		case errors.Is(err, service.ErrQueueTimeoutZero):
			return nil, response.NewValidationErrorResponse("queue_timeout", "queue_timeout must be greater than 0")
		case errors.Is(err, service.ErrQueueTimeoutTooLarge):
			return nil, response.NewValidationErrorResponse("queue_timeout", "queue_timeout exceeds max_queue_timeout_seconds")
		default:
			return nil, response.NewExceptionResponse(err)
		}
	}
	if in.MinVram == nil {
		return nil, response.NewValidationErrorResponse("min_vram", "min_vram is required")
	}

	normalizedTaskArgs, err := models.NormalizeTaskArgsModelNames(in.TaskArgs, in.TaskType)
	if err != nil {
		if errors.Is(err, models.ErrInvalidTaskDType) {
			return nil, response.NewValidationErrorResponse("task_args", err.Error())
		}
		return nil, response.NewExceptionResponse(err)
	}
	in.TaskArgs = normalizedTaskArgs

	taskVersion, err := models.ParseTaskArgsVersion(in.TaskArgs)
	if err != nil {
		return nil, response.NewValidationErrorResponse("task_args", err.Error())
	}
	taskSize, err := models.DeriveTaskSize(in.TaskArgs, in.TaskType)
	if err != nil {
		return nil, response.NewValidationErrorResponse("task_args", err.Error())
	}
	modelIDs, err := models.DeriveTaskModelIDs(in.TaskArgs, in.TaskType)
	if err != nil {
		return nil, response.NewValidationErrorResponse("task_args", err.Error())
	}

	_, err = models.GetTaskByIDCommitment(c.Request.Context(), config.GetDB(), in.TaskIDCommitment)
	if err == nil {
		return nil, response.NewValidationErrorResponse("task_id_commitment", "Task already uploaded")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, response.NewExceptionResponse(err)
	}

	requiredGPUVRAM := uint64(0)
	if in.RequiredGPUVram != nil {
		requiredGPUVRAM = *in.RequiredGPUVram
	}
	requirements, err := service.PrepareTaskModelRequirements(c.Request.Context(), config.GetDB(), &models.InferenceTask{
		TaskType: in.TaskType, TaskArgs: in.TaskArgs, TaskVersion: taskVersion,
		MinVRAM: *in.MinVram, RequiredGPU: requiredGPU, RequiredGPUVRAM: requiredGPUVRAM,
	})
	if err != nil {
		return nil, modelRequirementsErrorResponse(err)
	}
	if err := service.ValidateRequiredGPUPlatform(in.TaskType, requirements.RequireLinuxCuda, requiredGPU); err != nil {
		return nil, response.NewValidationErrorResponse("required_gpu", err.Error())
	}

	if in.TaskType == models.TaskTypeSDFTLora && c.ContentType() == "multipart/form-data" {
		form, err := c.MultipartForm()
		if err != nil {
			return nil, response.NewExceptionResponse(err)
		}
		if files, ok := form.File["checkpoint"]; ok {
			if len(files) != 1 {
				return nil, response.NewValidationErrorResponse("checkpoint", "More than one checkpoint file uploaded")
			}
			checkpoint := files[0]

			appConfig := config.GetConfig()

			taskDir := filepath.Join(appConfig.DataDir.InferenceTasks, in.TaskIDCommitment, "input")
			if err = os.MkdirAll(taskDir, 0o711); err != nil {
				return nil, response.NewExceptionResponse(err)
			}
			checkpointFilename := filepath.Join(taskDir, "checkpoint.zip")
			if err := c.SaveUploadedFile(checkpoint, checkpointFilename); err != nil {
				return nil, response.NewExceptionResponse(err)
			}
		}
	}

	samplingSeedBytes := make([]byte, 32)
	if _, err := rand.Read(samplingSeedBytes); err != nil {
		return nil, response.NewExceptionResponse(err)
	}
	samplingSeed := hexutil.Encode(samplingSeedBytes)

	task := &models.InferenceTask{
		TaskArgs:         in.TaskArgs,
		TaskIDCommitment: in.TaskIDCommitment,
		Creator:          address,
		SamplingSeed:     samplingSeed,
		Nonce:            in.Nonce,
		Status:           models.TaskQueued,
		TaskType:         in.TaskType,
		TaskVersion:      taskVersion,
		MinVRAM:          *in.MinVram,
		RequiredGPU:      requiredGPU,
		RequiredGPUVRAM:  requiredGPUVRAM,
		TaskFee:          in.TaskFee,
		TaskSize:         taskSize,
		ModelIDs:         modelIDs,
		QueueTimeout:     queueTimeout,
		CreateTime: sql.NullTime{
			Time:  time.Now(),
			Valid: true,
		},
	}
	task.SetModelRequirements(requirements)
	if task.TaskType == models.TaskTypeSDFTLora {
		task.Timeout = in.Timeout
	}

	if err := service.CreateTask(c.Request.Context(), config.GetDB(), task); err != nil {
		if errors.Is(err, service.ErrUnsupportedRequiredGPUPlatform) {
			return nil, response.NewValidationErrorResponse("required_gpu", err.Error())
		}
		if errors.Is(err, service.ErrInvalidTaskArgs) {
			return nil, response.NewValidationErrorResponse("task_args", err.Error())
		}
		if errors.Is(err, service.ErrInsufficientRelayAccount) {
			return nil, response.NewValidationErrorResponse("task_fee", "Insufficient relay account balance")
		}
		if errors.Is(err, service.ErrModelNotWhitelisted) {
			return nil, response.NewValidationErrorResponse("task_args", "Model not allowed")
		}
		return nil, response.NewExceptionResponse(err)
	}

	return &TaskResponse{Data: &InferenceTask{
		Sequence:         uint64(task.ID),
		TaskArgs:         task.TaskArgs,
		TaskIDCommitment: task.TaskIDCommitment,
		Creator:          task.Creator,
		SamplingSeed:     task.SamplingSeed,
		Nonce:            task.Nonce,
		Status:           task.Status,
		TaskType:         task.TaskType,
		TaskVersion:      task.TaskVersion,
		MinVRAM:          task.MinVRAM,
		RequiredGPU:      task.RequiredGPU,
		RequiredGPUVRAM:  task.RequiredGPUVRAM,
		TaskFee:          task.TaskFee,
		TaskSize:         task.TaskSize,
		ModelIDs:         task.ModelIDs,
		CreateTime:       &task.CreateTime.Time,
		Timeout:          task.Timeout,
	}}, nil
}
