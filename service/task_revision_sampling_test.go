package service

import (
	"context"
	"crynux_relay/models"
	"errors"
	"net/http"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestDrawTaskRevisionsWeightsCompleteSets(t *testing.T) {
	old := time.Unix(1, 0)
	newer := time.Unix(2, 0)
	base, component := models.Hash32{1}, models.Hash32{2}
	slots := []taskRevisionSlot{{hash: base, indexes: []int{0}}, {hash: component, indexes: []int{1, 2}}}
	holders := []*taskRevisionHolder{
		{sources: map[models.Hash32]map[models.Hash32]taskRevisionFile{
			base:      {{3}: {revision: testCommitA, seen: &old}},
			component: {{4}: {revision: testCommitC}, {5}: {revision: testCommitD}},
		}},
		{sources: map[models.Hash32]map[models.Hash32]taskRevisionFile{
			base:      {{6}: {revision: testCommitB, seen: &newer}},
			component: {{4}: {revision: testCommitC}},
		}},
	}
	// The old base has two component choices (2 × 1), the new base has
	// one (1 × 2). Each holder contributes half of the total weight.
	for _, tc := range []struct {
		ticket float64
		base   string
	}{{0.49, testCommitA}, {0.51, testCommitB}} {
		got := drawTaskRevisions(slots, holders, func() float64 { return tc.ticket })
		if got[0] != tc.base || got[1] == "" || got[1] != got[2] {
			t.Fatalf("ticket %v resolved %v", tc.ticket, got)
		}
	}
}

func TestPrepareTaskModelRequirementsFallsBackWhenSamplingPlatformProbeFails(t *testing.T) {
	initServiceTestConfig(t)
	for _, tc := range []struct {
		name       string
		fallbackOK bool
	}{
		{name: "loaded revision can run", fallbackOK: true},
		{name: "loaded revision still needs to pass platform detection"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newTaskBaseModelTestDB(t)
			for _, node := range []models.Node{
				{Address: "0xwin", Status: models.NodeStatusAvailable, GPUName: "GPU+Windows", GPUVram: 24, MajorVersion: 3, MinorVersion: 8},
				{Address: "0xlinux", Status: models.NodeStatusAvailable, GPUName: "GPU+docker", GPUVram: 24, MajorVersion: 3, MinorVersion: 8},
			} {
				if err := db.Create(&node).Error; err != nil {
					t.Fatal(err)
				}
			}
			a := testModelFile(t, "org/llm", testCommitA)
			b := testModelFile(t, "org/llm", testCommitB)
			seedNodeModelFiles(t, db, "0xwin", a)
			seedNodeModelFiles(t, db, "0xlinux", b)
			seedNodeMemory(t, db, "0xlinux", b)

			pathA := "/org/llm/resolve/" + testCommitA + "/config.json"
			pathB := "/org/llm/resolve/" + testCommitB + "/config.json"
			requests := make(chan string, 8)
			useHuggingFaceServer(t, func(w http.ResponseWriter, r *http.Request) {
				requests <- r.URL.Path
				switch r.URL.Path {
				case pathA:
					w.WriteHeader(http.StatusNotFound)
				case pathB:
					if tc.fallbackOK {
						writeJSON(w, map[string]any{"quantization_config": map[string]string{"quant_method": "awq"}})
					} else {
						w.WriteHeader(http.StatusServiceUnavailable)
					}
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			})
			task := revisionTestTask(models.TaskTypeLLM, `{"version":"3.8.0","dtype":"float16","model":"org/llm"}`)
			got, err := PrepareTaskModelRequirements(context.Background(), db, task)
			if tc.fallbackOK {
				if err != nil {
					t.Fatal(err)
				}
				if got.Entries[0].Revision != testCommitB || !got.RequireLinuxCuda {
					t.Fatalf("unexpected fallback requirements: %+v", got)
				}
			} else if !errors.Is(err, ErrBaseModelCheckUnavailable) {
				t.Fatalf("got %v, want the platform error for the loaded revision", err)
			}
			if len(requests) != 2 {
				t.Fatalf("got %d Hub requests, want 2", len(requests))
			}
			if first, second := <-requests, <-requests; first != pathA || second != pathB {
				t.Fatalf("got Hub lookup order %q then %q, want %q then %q", first, second, pathA, pathB)
			}
		})
	}
}

func TestPrepareTaskModelRequirementsUsesModelPlatformBeforeSampling(t *testing.T) {
	initServiceTestConfig(t)
	for _, tc := range []struct {
		name         string
		memoryHit    bool
		dbCacheLinux bool
		wantReads    int
	}{
		{name: "persistent cache", wantReads: 1},
		{name: "in-memory cache", memoryHit: true},
		{name: "first candidate missing from cache but another is cached", dbCacheLinux: true, wantReads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newTaskBaseModelTestDB(t)
			for _, node := range []models.Node{
				{Address: "0xwin", Status: models.NodeStatusAvailable, GPUName: "GPU+Windows", GPUVram: 24, MajorVersion: 3, MinorVersion: 8},
				{Address: "0xlinux", Status: models.NodeStatusAvailable, GPUName: "GPU+docker", GPUVram: 24, MajorVersion: 3, MinorVersion: 8},
			} {
				if err := db.Create(&node).Error; err != nil {
					t.Fatal(err)
				}
			}
			repository := "org/llm"
			windowsOnly, linux := testCommitA, testCommitB
			if tc.memoryHit {
				windowsOnly, linux = linux, windowsOnly
				putRuntimeConstraintMemory(runtimeConstraintCacheKey("llm", repository, windowsOnly), true, "hub_config", time.Minute)
			} else if tc.dbCacheLinux {
				seedRuntimeConstraint(t, db, repository, linux, true)
			} else {
				seedRuntimeConstraint(t, db, repository, windowsOnly, true)
			}
			hubRequests := 0
			useHuggingFaceServer(t, func(w http.ResponseWriter, r *http.Request) {
				hubRequests++
				w.WriteHeader(http.StatusNotFound)
			})
			seedNodeModelFiles(t, db, "0xwin", testModelFile(t, repository, windowsOnly))
			seedNodeModelFiles(t, db, "0xlinux", testModelFile(t, repository, linux))
			newest := time.Now().UTC()
			if err := db.Model(&models.ModelFile{}).Where("model_file_hash = ?", testModelFileHash(t, repository, windowsOnly).Bytes()).Update("first_seen_at", newest).Error; err != nil {
				t.Fatal(err)
			}

			reads := 0
			if err := db.Callback().Query().After("gorm:query").Register("test:platform_cache_reads", func(tx *gorm.DB) {
				if tx.Statement.Table == "model_runtime_constraints" {
					reads++
				}
			}); err != nil {
				t.Fatal(err)
			}
			task := revisionTestTask(models.TaskTypeLLM, `{"version":"3.8.0","dtype":"float16","model":"org/llm"}`)
			got, err := PrepareTaskModelRequirements(context.Background(), db, task)
			if err != nil {
				t.Fatal(err)
			}
			if !got.RequireLinuxCuda || got.Entries[0].Revision != linux {
				t.Fatalf("got revision %s with Linux CUDA requirement %v; want %s with Linux CUDA", got.Entries[0].Revision, got.RequireLinuxCuda, linux)
			}
			if reads != tc.wantReads {
				t.Fatalf("platform cache reads = %d, want %d", reads, tc.wantReads)
			}
			if hubRequests != 0 {
				t.Fatalf("Hub requests = %d, want 0", hubRequests)
			}
		})
	}
}

func TestPrepareTaskModelRequirementsUsesCompleteEligibleHolder(t *testing.T) {
	initServiceTestConfig(t)
	db := newTaskBaseModelTestDB(t)
	ctx := context.Background()
	base := func(revision string) models.ModelFile {
		entry := testModelFileEntry("org/base", revision)
		entry.Format = models.ImageBaseModelFormat
		file, err := models.NewModelFile(entry)
		if err != nil {
			t.Fatal(err)
		}
		return *file
	}
	baseA, baseB := base(testCommitA), base(testCommitB)
	component, err := models.NewModelFile(models.ModelFileEntry{
		SourceType: models.ModelSourceTypeHuggingFace, Repository: "org/component", Format: "gguf", Revision: testCommitC,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range []models.Node{
		{Address: "0xcomplete", Status: models.NodeStatusBusy, GPUName: "GPU+docker", GPUVram: 24, MajorVersion: 3, MinorVersion: 8},
		{Address: "0xincomplete", Status: models.NodeStatusAvailable, GPUName: "GPU+docker", GPUVram: 24, MajorVersion: 3, MinorVersion: 8},
		{Address: "0xineligible", Status: models.NodeStatusAvailable, GPUName: "GPU+docker", GPUVram: 8, MajorVersion: 3, MinorVersion: 8},
	} {
		if err := db.Create(&node).Error; err != nil {
			t.Fatal(err)
		}
	}
	seedNodeModelFiles(t, db, "0xcomplete", baseA, *component)
	seedNodeModelFiles(t, db, "0xincomplete", baseB)
	seedNodeModelFiles(t, db, "0xineligible", baseB, *component)
	seedRuntimeConstraint(t, db, "org/base", testCommitA, false)
	task := revisionTestTask(models.TaskTypeSD, `{"version":"3.8.0","dtype":"float16","base_model":{"name":"org/base"},"components":{"transformer":{"repo":"org/component","format":"gguf","revision":"`+testCommitC+`"}}}`)
	task.MinVRAM = 24
	got, err := PrepareTaskModelRequirements(ctx, db, task)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Entries) != 2 || got.Entries[0].Revision != testCommitA || got.Entries[1].Revision != testCommitC {
		t.Fatalf("unexpected entries: %+v", got.Entries)
	}
}
