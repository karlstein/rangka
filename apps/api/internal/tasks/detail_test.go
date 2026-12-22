package tasks

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

func TestNormalizeTaskDetailSerializesEmptyArrays(t *testing.T) {
	detail := normalizeTaskDetail(TaskDetail{
		Task: Task{
			ID:    uuid.New(),
			Code:  "RGK-1",
			Title: "Task tanpa komentar",
		},
	})

	raw, err := json.Marshal(detail)
	if err != nil {
		t.Fatalf("marshal TaskDetail: %v", err)
	}

	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal TaskDetail: %v", err)
	}

	for _, key := range []string{"doc_links", "activities", "comments"} {
		if string(decoded[key]) != "[]" {
			t.Fatalf("expected %s to serialize as [], got %s", key, string(decoded[key]))
		}
	}
}
