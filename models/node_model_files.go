package models

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// NodeModelFileRow is one model file held on a node's disk together with its
// source hash from the model_files catalog.
type NodeModelFileRow struct {
	NodeAddress         string
	ModelFileHash       []byte
	ModelFileSourceHash []byte
}

// OnlineNodeModelFileBySource is one exact model file of a source held by an
// Available or Busy node.
type OnlineNodeModelFileBySource struct {
	NodeAddress   string
	ModelFileHash []byte
	CanonicalJSON JSONText
}

type OnlineTaskModelFile struct {
	NodeAddress         string
	ModelFileHash       []byte
	ModelFileSourceHash []byte
	CanonicalJSON       JSONText
	FirstSeenAt         *time.Time
	Status              NodeStatus
	GPUName             string
	GPUVram             uint64
	MajorVersion        uint64
	MinorVersion        uint64
	PatchVersion        uint64
	HealthBase          float64
	HealthUpdatedAt     sql.NullTime
	HealthExcluded      bool
}

// ListOnlineTaskModelFiles returns holders of the task's candidate files.
func ListOnlineTaskModelFiles(ctx context.Context, db *gorm.DB, sources, exact []Hash32) ([]OnlineTaskModelFile, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	query := db.WithContext(ctx).Table("model_files AS f").
		Select("nm.node_address, f.model_file_hash, f.model_file_source_hash, f.canonical_json, f.first_seen_at, n.status, n.gpu_name, n.gpu_vram, n.major_version, n.minor_version, n.patch_version, n.health_base, n.health_updated_at, n.health_excluded").
		Joins("JOIN node_models AS nm ON nm.model_file_hash = f.model_file_hash").
		Joins("JOIN nodes AS n ON n.address = nm.node_address").
		Where("n.status IN ?", []NodeStatus{NodeStatusAvailable, NodeStatusBusy})

	var rows []OnlineTaskModelFile
	if len(sources) != 0 {
		var candidates []OnlineTaskModelFile
		if err := query.Session(&gorm.Session{}).Where("f.model_file_source_hash IN ?", modelFileQueryKeys(sources)).Find(&candidates).Error; err != nil {
			return nil, err
		}
		rows = candidates
	}
	if len(exact) != 0 {
		var candidates []OnlineTaskModelFile
		if err := query.Session(&gorm.Session{}).Where("f.model_file_hash IN ?", modelFileQueryKeys(exact)).Find(&candidates).Error; err != nil {
			return nil, err
		}
		rows = append(rows, candidates...)
	}
	return rows, nil
}

func modelFileQueryKeys(hashes []Hash32) [][]byte {
	keys := make([][]byte, 0, len(hashes))
	for _, hash := range hashes {
		keys = append(keys, hash.Bytes())
	}
	return keys
}

// ListOnlineNodeModelFilesBySourceHash returns exact files of the given source
// that Available or Busy nodes hold on disk. Paused, pending, and quit nodes
// are excluded.
func ListOnlineNodeModelFilesBySourceHash(ctx context.Context, db *gorm.DB, sourceHash Hash32) ([]OnlineNodeModelFileBySource, error) {
	dbCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var rows []OnlineNodeModelFileBySource
	err := db.WithContext(dbCtx).Table("node_models").
		Select("node_models.node_address AS node_address, node_models.model_file_hash AS model_file_hash, model_files.canonical_json AS canonical_json").
		Joins("INNER JOIN model_files ON model_files.model_file_hash = node_models.model_file_hash").
		Joins("INNER JOIN nodes ON nodes.address = node_models.node_address").
		Where("model_files.model_file_source_hash = ?", sourceHash.Bytes()).
		Where("nodes.status IN ?", []NodeStatus{NodeStatusAvailable, NodeStatusBusy}).
		Order("node_models.node_address, node_models.model_file_hash").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// ListNodeModelFileRows returns the disk inventory of the given nodes in
// deterministic order. An empty address list returns the inventory of every node.
func ListNodeModelFileRows(ctx context.Context, db *gorm.DB, nodeAddresses ...string) ([]NodeModelFileRow, error) {
	dbCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	query := db.WithContext(dbCtx).Model(&NodeModel{}).
		Select("node_models.node_address AS node_address, node_models.model_file_hash AS model_file_hash, model_files.model_file_source_hash AS model_file_source_hash").
		Joins("INNER JOIN model_files ON model_files.model_file_hash = node_models.model_file_hash").
		Order("node_models.node_address, node_models.model_file_hash")
	if len(nodeAddresses) > 0 {
		query = query.Where("node_models.node_address IN ?", nodeAddresses)
	}
	var rows []NodeModelFileRow
	if err := query.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// NodeModelSourceExists reports whether any node holds a model file with the source hash.
func NodeModelSourceExists(ctx context.Context, db *gorm.DB, sourceHash Hash32) (bool, error) {
	dbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var count int64
	err := db.WithContext(dbCtx).Model(&NodeModel{}).
		Joins("INNER JOIN model_files ON model_files.model_file_hash = node_models.model_file_hash").
		Where("model_files.model_file_source_hash = ?", sourceHash.Bytes()).
		Limit(1).
		Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// DeleteNodeModelsByNodeAddress removes the whole disk inventory of a node.
func DeleteNodeModelsByNodeAddress(ctx context.Context, db *gorm.DB, nodeAddress string) error {
	dbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return db.WithContext(dbCtx).Where("node_address = ?", nodeAddress).Delete(&NodeModel{}).Error
}

// DeleteNodeModelsByFileHashes removes the given files from a node's disk inventory.
func DeleteNodeModelsByFileHashes(ctx context.Context, db *gorm.DB, nodeAddress string, hashes []Hash32) error {
	if len(hashes) == 0 {
		return nil
	}
	dbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return db.WithContext(dbCtx).
		Where("node_address = ?", nodeAddress).
		Where("model_file_hash IN ?", hashesToBytes(hashes)).
		Delete(&NodeModel{}).Error
}

// ListNodeInMemoryModels returns the in-memory model rows of every node.
func ListNodeInMemoryModels(ctx context.Context, db *gorm.DB) ([]NodeInMemoryModel, error) {
	dbCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var rows []NodeInMemoryModel
	if err := db.WithContext(dbCtx).Order("node_address").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ListNodeInMemoryModelsByAddresses returns the in-memory model rows of the
// given nodes. An empty address list returns no rows.
func ListNodeInMemoryModelsByAddresses(ctx context.Context, db *gorm.DB, addresses []string) ([]NodeInMemoryModel, error) {
	if len(addresses) == 0 {
		return nil, nil
	}
	dbCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var rows []NodeInMemoryModel
	if err := db.WithContext(dbCtx).
		Where("node_address IN ?", addresses).
		Order("node_address").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ModelRepositoryNodeCount holds the distinct node counts of one model repository.
type ModelRepositoryNodeCount struct {
	OnDisk   int64
	InMemory int64
}

// CountNodesByModelRepository returns, per model repository, the number of
// distinct nodes that hold any file of the repository on disk and the number
// of distinct nodes that currently hold any file of the repository in memory.
func CountNodesByModelRepository(ctx context.Context, db *gorm.DB) (map[string]ModelRepositoryNodeCount, error) {
	dbCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	type diskRow struct {
		NodeAddress   string
		CanonicalJSON JSONText
	}
	var diskRows []diskRow
	if err := db.WithContext(dbCtx).Model(&NodeModel{}).
		Select("node_models.node_address AS node_address, model_files.canonical_json AS canonical_json").
		Joins("INNER JOIN model_files ON model_files.model_file_hash = node_models.model_file_hash").
		Find(&diskRows).Error; err != nil {
		return nil, err
	}
	onDisk := make(map[string]map[string]struct{})
	for _, row := range diskRows {
		repository, err := repositoryOfCanonicalJSON(row.CanonicalJSON)
		if err != nil {
			return nil, err
		}
		addNodeToRepository(onDisk, repository, row.NodeAddress)
	}

	inMemoryRows, err := ListNodeInMemoryModels(ctx, db)
	if err != nil {
		return nil, err
	}
	inMemory := make(map[string]map[string]struct{})
	if len(inMemoryRows) > 0 {
		hashSet := make(map[Hash32]struct{})
		for i := range inMemoryRows {
			hashes, err := inMemoryRows[i].FileHashes()
			if err != nil {
				return nil, err
			}
			for _, hash := range hashes {
				hashSet[hash] = struct{}{}
			}
		}
		hashes := make([]Hash32, 0, len(hashSet))
		for hash := range hashSet {
			hashes = append(hashes, hash)
		}
		files, err := GetModelFiles(ctx, db, hashes)
		if err != nil {
			return nil, err
		}
		repositoryByHash := make(map[Hash32]string, len(files))
		for _, file := range files {
			hash, err := Hash32FromBytes(file.ModelFileHash)
			if err != nil {
				return nil, err
			}
			repository, err := repositoryOfCanonicalJSON(file.CanonicalJSON)
			if err != nil {
				return nil, err
			}
			repositoryByHash[hash] = repository
		}
		for i := range inMemoryRows {
			hashes, err := inMemoryRows[i].FileHashes()
			if err != nil {
				return nil, err
			}
			for _, hash := range hashes {
				if repository, ok := repositoryByHash[hash]; ok {
					addNodeToRepository(inMemory, repository, inMemoryRows[i].NodeAddress)
				}
			}
		}
	}

	counts := make(map[string]ModelRepositoryNodeCount, len(onDisk))
	for repository, nodes := range onDisk {
		counts[repository] = ModelRepositoryNodeCount{OnDisk: int64(len(nodes)), InMemory: int64(len(inMemory[repository]))}
	}
	return counts, nil
}

func addNodeToRepository(target map[string]map[string]struct{}, repository, nodeAddress string) {
	nodes, ok := target[repository]
	if !ok {
		nodes = make(map[string]struct{})
		target[repository] = nodes
	}
	nodes[nodeAddress] = struct{}{}
}

func repositoryOfCanonicalJSON(data []byte) (string, error) {
	var entry struct {
		Repository string `json:"repository"`
	}
	if err := json.Unmarshal(data, &entry); err != nil {
		return "", fmt.Errorf("decode model file canonical json: %w", err)
	}
	return entry.Repository, nil
}

// GetNodeModelDownloadSelectionsByNodeAddress returns every download selection of a node.
func GetNodeModelDownloadSelectionsByNodeAddress(ctx context.Context, db *gorm.DB, nodeAddress string) ([]NodeModelDownloadSelection, error) {
	dbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var selections []NodeModelDownloadSelection
	if err := db.WithContext(dbCtx).Where("node_address = ?", nodeAddress).Find(&selections).Error; err != nil {
		return nil, err
	}
	return selections, nil
}

// DeleteNodeModelDownloadSelectionsByIDs deletes selection records by primary key.
func DeleteNodeModelDownloadSelectionsByIDs(ctx context.Context, db *gorm.DB, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	dbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return db.WithContext(dbCtx).Where("id IN ?", ids).Delete(&NodeModelDownloadSelection{}).Error
}
