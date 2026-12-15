package service

import (
	"context"
	"crynux_relay/config"
	"crynux_relay/models"
	"crynux_relay/service/huggingface"
	"errors"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

var (
	ErrInvalidBaseModel          = errors.New("invalid base model")
	ErrBaseModelCheckUnavailable = errors.New("base model check temporarily unavailable")
	ErrInvalidTaskModelArgs      = errors.New("invalid task model args")
)

var (
	hfClientMu sync.Mutex
	hfClient   *huggingface.Client
)

func getHuggingFaceClient() *huggingface.Client {
	hfClientMu.Lock()
	defer hfClientMu.Unlock()
	if hfClient != nil {
		return hfClient
	}
	cfg := config.GetConfig().HuggingFace
	hfClient = huggingface.NewClient(
		cfg.APIBaseURL,
		time.Duration(cfg.TimeoutSeconds*float64(time.Second)),
		time.Duration(cfg.CacheTTLSeconds*float64(time.Second)),
	)
	return hfClient
}

// SetHuggingFaceClientForTest replaces the Hub client used by ValidateTaskBaseModel.
func SetHuggingFaceClientForTest(client *huggingface.Client) {
	hfClientMu.Lock()
	defer hfClientMu.Unlock()
	hfClient = client
}

// PrepareTaskModelRequirements derives the model file requirements of a task
// from its TaskArgs and registers the exact model files in the catalog.
//
// Every required entry is frozen to a commit SHA. An entry with an empty
// revision reuses a commit already held by Available or Busy nodes when one
// exists; otherwise Relay resolves HuggingFace main. An explicit revision is
// resolved to its commit SHA unless it is already a held commit.
func PrepareTaskModelRequirements(ctx context.Context, db *gorm.DB, task *models.InferenceTask) (*models.TaskModelRequirements, error) {
	taskType, taskArgs := task.TaskType, task.TaskArgs
	requirements, err := models.DeriveTaskModelRequirements(taskArgs, taskType)
	if err != nil {
		return nil, errors.Join(ErrInvalidTaskModelArgs, err)
	}

	client := getHuggingFaceClient()
	revisions := make(map[int]string)
	for index, entry := range requirements.Entries {
		if entry.Revision == "" {
			continue
		}
		if models.IsCommitSHA(entry.Revision) {
			hash, err := entry.ModelFileHash()
			if err != nil {
				return nil, err
			}
			held, err := models.NodeModelExists(ctx, db, hash)
			if err != nil {
				return nil, err
			}
			if held {
				continue
			}
		}
		sha, err := client.ResolveRevision(ctx, entry.Repository, entry.Revision)
		if err != nil {
			return nil, hubValidationError(err)
		}
		revisions[index] = sha
	}
	if err := requirements.ResolveRevisions(revisions); err != nil {
		return nil, err
	}

	method, err := taskArgsQuantMethod(taskArgs)
	if err != nil {
		return nil, err
	}
	selectionTask := *task
	selectionTask.RequireLinuxCuda = isTaskArgsLinuxCudaOnlyQuantMethod(method)
	requireLinuxCuda := selectionTask.RequireLinuxCuda
	platformResolved := requireLinuxCuda
	resolvePlatform := func(revisions ...string) (bool, error) {
		base := requirements.Entries[0]
		required, err := resolveModelLinuxCuda(ctx, db, taskType, base.Repository, revisions...)
		if err != nil {
			return false, err
		}
		requireLinuxCuda, platformResolved = required, true
		return required, nil
	}
	revisions, err = sampleTaskRevisions(ctx, db, &selectionTask, requirements.Entries, resolvePlatform)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		log.WithError(err).Warn("Task creation: weighted revision selection failed, using standard revision resolution")
		revisions = nil
	}
	if revisions == nil {
		revisions, err = resolveUnheldTaskRevisions(ctx, db, client, taskType, requirements.Entries)
		if err != nil {
			return nil, err
		}
	}
	if err := requirements.ResolveRevisions(revisions); err != nil {
		return nil, err
	}
	files, err := requirements.ModelFiles()
	if err != nil {
		return nil, err
	}
	if err := models.UpsertModelFiles(ctx, db, files); err != nil {
		return nil, err
	}
	if !platformResolved && len(requirements.Entries) != 0 {
		if _, err := resolvePlatform(requirements.Entries[0].Revision); err != nil {
			return nil, err
		}
	}
	requirements.RequireLinuxCuda = requireLinuxCuda
	return requirements, nil
}

func resolveUnheldTaskRevisions(ctx context.Context, db *gorm.DB, client *huggingface.Client, taskType models.TaskType, entries []models.ModelFileEntry) (map[int]string, error) {
	revisions := make(map[int]string)
	bySource := make(map[models.Hash32]string)
	for index, entry := range entries {
		if entry.Revision != "" {
			continue
		}
		source, err := entry.ModelFileSourceHash()
		if err != nil {
			return nil, err
		}
		if revision, ok := bySource[source]; ok {
			revisions[index] = revision
			continue
		}
		selected, found, err := SelectNetworkModelFileRevision(ctx, db, entry)
		if err != nil {
			return nil, err
		}
		if found {
			revisions[index] = selected.Revision
			bySource[source] = selected.Revision
			continue
		}

		// SD/Video entries[0] is always the base pipeline from DeriveTaskModelRequirements.
		requirePipeline := (taskType == models.TaskTypeSD || taskType == models.TaskTypeVideo) && index == 0
		if requirePipeline {
			if err := validateEntryOnHub(ctx, client, taskType, entry, true); err != nil {
				return nil, hubValidationError(err)
			}
		}
		sha, err := client.ResolveRevision(ctx, entry.Repository, "main")
		if err != nil {
			return nil, hubValidationError(err)
		}
		revisions[index] = sha
		bySource[source] = sha
	}
	return revisions, nil
}

// validateEntryOnHub checks that the repository of a model entry exists.
// requirePipeline is true only for the SD/Video base_model entry; other entries,
// including Diffusers-format components, are validated as public repositories.
func validateEntryOnHub(ctx context.Context, client *huggingface.Client, taskType models.TaskType, entry models.ModelFileEntry, requirePipeline bool) error {
	if !requirePipeline {
		return client.ValidateBaseModel(ctx, huggingface.ModelKindRepository, entry.Repository)
	}
	if taskType == models.TaskTypeVideo {
		return client.ValidateBaseModel(ctx, huggingface.ModelKindVideo, entry.Repository)
	}
	return client.ValidateBaseModel(ctx, huggingface.ModelKindSD, entry.Repository)
}

func hubValidationError(err error) error {
	if errors.Is(err, huggingface.ErrServiceUnavailable) {
		return ErrBaseModelCheckUnavailable
	}
	if strings.TrimSpace(err.Error()) == "" {
		return ErrInvalidBaseModel
	}
	return errors.Join(ErrInvalidBaseModel, err)
}
