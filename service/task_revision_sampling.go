package service

import (
	"context"
	"crynux_relay/models"
	"encoding/json"
	"math"
	"math/rand/v2"
	"slices"
	"time"

	"gorm.io/gorm"
)

const newestBaseRevisionWeight = 2

type taskRevisionFile struct {
	revision string
	seen     *time.Time
}

type taskRevisionSlot struct {
	exact   bool
	hash    models.Hash32
	indexes []int
}

type taskRevisionHolder struct {
	node    *NodeIndexEntry
	sources map[models.Hash32]map[models.Hash32]taskRevisionFile
	exact   map[models.Hash32]struct{}
}

func sampleTaskRevisions(
	ctx context.Context, db *gorm.DB, task *models.InferenceTask, entries []models.ModelFileEntry,
	resolvePlatform func(revisions ...string) (bool, error),
) (map[int]string, error) {
	var slots []taskRevisionSlot
	slotBySource := make(map[models.Hash32]int)
	var sources, exact []models.Hash32
	for i, entry := range entries {
		if entry.Revision != "" {
			hash, err := entry.ModelFileHash()
			if err != nil {
				return nil, err
			}
			exact = append(exact, hash)
			slots = append(slots, taskRevisionSlot{exact: true, hash: hash})
			continue
		}
		hash, err := entry.ModelFileSourceHash()
		if err != nil {
			return nil, err
		}
		if slot, ok := slotBySource[hash]; ok {
			slots[slot].indexes = append(slots[slot].indexes, i)
			continue
		}
		slotBySource[hash] = len(slots)
		sources = append(sources, hash)
		slots = append(slots, taskRevisionSlot{hash: hash, indexes: []int{i}})
	}
	if len(sources) == 0 {
		return nil, nil
	}
	rows, err := models.ListOnlineTaskModelFiles(ctx, db, sources, models.SortedUniqueHashes(exact))
	if err != nil {
		return nil, err
	}

	holders := make(map[string]*taskRevisionHolder)
	nodes := make([]*NodeIndexEntry, 0)
	files := make(map[models.Hash32]taskRevisionFile)
	for _, row := range rows {
		hash, err := models.Hash32FromBytes(row.ModelFileHash)
		if err != nil {
			return nil, err
		}
		source, err := models.Hash32FromBytes(row.ModelFileSourceHash)
		if err != nil {
			return nil, err
		}
		holder := holders[row.NodeAddress]
		if holder == nil {
			holder = &taskRevisionHolder{
				node: &NodeIndexEntry{
					Address: row.NodeAddress, Status: row.Status, GPUName: row.GPUName, GPUVram: row.GPUVram,
					MajorVersion: row.MajorVersion, MinorVersion: row.MinorVersion, PatchVersion: row.PatchVersion,
					HealthBase: row.HealthBase, HealthUpdatedAt: row.HealthUpdatedAt, HealthExcluded: row.HealthExcluded,
				},
				sources: make(map[models.Hash32]map[models.Hash32]taskRevisionFile),
				exact:   make(map[models.Hash32]struct{}),
			}
			holders[row.NodeAddress] = holder
			nodes = append(nodes, holder.node)
		}
		holder.exact[hash] = struct{}{}
		if _, needed := slotBySource[source]; !needed {
			continue
		}
		file, ok := files[hash]
		if !ok {
			var entry models.ModelFileEntry
			if err := json.Unmarshal(row.CanonicalJSON, &entry); err != nil {
				return nil, err
			}
			file = taskRevisionFile{revision: models.NormalizeCommitRevision(entry.Revision), seen: row.FirstSeenAt}
			files[hash] = file
		}
		if !models.IsCommitSHA(file.revision) {
			continue
		}
		if holder.sources[source] == nil {
			holder.sources[source] = make(map[models.Hash32]taskRevisionFile)
		}
		holder.sources[source][hash] = file
	}
	nodes = filterTaskNodeCapabilities(task, nodes, time.Now().UTC(), true)
	if len(nodes) == 0 {
		return nil, nil
	}
	nodes, err = filterIndexEntriesByNodeNamePolicy(ctx, nodes)
	if err != nil {
		return nil, err
	}
	complete := make([]*taskRevisionHolder, 0, len(nodes))
	for _, node := range nodes {
		holder := holders[node.Address]
		if holder.holdsAll(slots) {
			complete = append(complete, holder)
		}
	}
	if len(complete) != 0 && !task.RequireLinuxCuda {
		revisions := platformReferenceRevisions(entries[0], slots[0], complete)
		requireLinuxCuda, err := resolvePlatform(revisions...)
		if err != nil {
			return nil, err
		}
		if requireLinuxCuda {
			linuxHolders := complete[:0]
			for _, holder := range complete {
				if isLinuxCudaPlatform(holder.node.GPUName) {
					linuxHolders = append(linuxHolders, holder)
				}
			}
			complete = linuxHolders
		}
	}
	return drawTaskRevisions(slots, complete, rand.Float64), nil
}

func platformReferenceRevisions(base models.ModelFileEntry, slot taskRevisionSlot, holders []*taskRevisionHolder) []string {
	if slot.exact {
		return []string{base.Revision}
	}
	var revisions []string
	seen := make(map[string]struct{})
	for _, holder := range holders {
		for _, file := range holder.sources[slot.hash] {
			revision := file.revision
			if _, ok := seen[revision]; ok {
				continue
			}
			seen[revision] = struct{}{}
			revisions = append(revisions, revision)
		}
	}
	slices.Sort(revisions)
	return revisions
}

func (h *taskRevisionHolder) holdsAll(slots []taskRevisionSlot) bool {
	for _, slot := range slots {
		if slot.exact {
			if _, ok := h.exact[slot.hash]; !ok {
				return false
			}
		} else if len(h.sources[slot.hash]) == 0 {
			return false
		}
	}
	return true
}

// drawTaskRevisions samples by node-combination pair. Log weights avoid
// enumerating the Cartesian product or overflowing its size.
func drawTaskRevisions(slots []taskRevisionSlot, holders []*taskRevisionHolder, random func() float64) map[int]string {
	if len(holders) == 0 {
		return nil
	}
	var newest time.Time
	if !slots[0].exact {
		for _, holder := range holders {
			for _, file := range holder.sources[slots[0].hash] {
				if file.seen != nil && file.seen.After(newest) {
					newest = *file.seen
				}
			}
		}
	}
	weight := func(slot int, file taskRevisionFile) float64 {
		if slot == 0 && file.seen != nil && file.seen.Equal(newest) {
			return newestBaseRevisionWeight
		}
		return 1
	}

	logWeights := make([]float64, len(holders))
	var maxWeight float64
	for i, holder := range holders {
		for j, slot := range slots {
			if slot.exact {
				continue
			}
			files := holder.sources[slot.hash]
			sum := float64(len(files))
			if j == 0 && !newest.IsZero() {
				sum = 0
				for _, file := range files {
					sum += weight(j, file)
				}
			}
			logWeights[i] += math.Log(sum)
		}
		maxWeight = max(maxWeight, logWeights[i])
	}
	var total float64
	for i := range logWeights {
		logWeights[i] = math.Exp(logWeights[i] - maxWeight)
		total += logWeights[i]
	}
	ticket := random() * total
	holder := holders[len(holders)-1]
	for i, w := range logWeights {
		ticket -= w
		if ticket < 0 {
			holder = holders[i]
			break
		}
	}

	revisions := make(map[int]string)
	for j, slot := range slots {
		if slot.exact {
			continue
		}
		files := holder.sources[slot.hash]
		var sum float64
		for _, file := range files {
			sum += weight(j, file)
		}
		ticket := random() * sum
		var selected string
		for _, file := range files {
			selected = file.revision
			ticket -= weight(j, file)
			if ticket < 0 {
				break
			}
		}
		for _, index := range slot.indexes {
			revisions[index] = selected
		}
	}
	return revisions
}
