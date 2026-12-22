package tasks

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rangka/api/internal/auth"
	"github.com/rangka/api/internal/httpx"
)

type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

func (h *Handler) ListTasks(w http.ResponseWriter, r *http.Request) {
	au, _ := auth.UserFromContext(r.Context())
	projID, err := uuid.Parse(r.PathValue("projectId"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "ID proyek tidak valid")
		return
	}
	list, err := h.svc.ListTasks(r.Context(), projID, au.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if list == nil {
		list = []Task{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"tasks":   list,
		"rollups": ComputeColumnRollup(list),
	})
}

func (h *Handler) CreateTask(w http.ResponseWriter, r *http.Request) {
	au, _ := auth.UserFromContext(r.Context())
	projID, err := uuid.Parse(r.PathValue("projectId"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "ID proyek tidak valid")
		return
	}
	var req struct {
		SprintID        *uuid.UUID      `json:"sprint_id"`
		ParentTaskID    *uuid.UUID      `json:"parent_task_id"`
		Title           string          `json:"title"`
		DescriptionJSON json.RawMessage `json:"description_json"`
		DescriptionText string          `json:"description_text"`
		DescriptionMD   string          `json:"description_md"`
		StatusID        *uuid.UUID      `json:"status_id"`
		Priority        string          `json:"priority"`
		StoryPoints     *int            `json:"story_points"`
		TShirtSize      string          `json:"tshirt_size"`
		AssigneeID      *uuid.UUID      `json:"assignee_id"`
		DueDate         *time.Time      `json:"due_date"`
		DocLink         *struct {
			DocumentID uuid.UUID  `json:"document_id"`
			BlockID    *uuid.UUID `json:"block_id"`
			BlockText  string     `json:"block_text"`
		} `json:"doc_link"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil || strings.TrimSpace(req.Title) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "Judul task wajib diisi")
		return
	}
	if req.StoryPoints == nil && req.TShirtSize != "" {
		if pts, ok := ParseStoryPointInput(req.TShirtSize); ok {
			req.StoryPoints = &pts
		}
	}

	in := CreateTaskInput{
		ProjectID:       projID,
		SprintID:        req.SprintID,
		ParentTaskID:    req.ParentTaskID,
		Title:           req.Title,
		DescriptionJSON: req.DescriptionJSON,
		DescriptionText: req.DescriptionText,
		DescriptionMD:   req.DescriptionMD,
		StatusID:        req.StatusID,
		Priority:        req.Priority,
		StoryPoints:     req.StoryPoints,
		AssigneeID:      req.AssigneeID,
		DueDate:         req.DueDate,
	}
	if req.DocLink != nil {
		in.DocLink = &struct {
			DocumentID uuid.UUID
			BlockID    *uuid.UUID
			BlockText  string
		}{
			DocumentID: req.DocLink.DocumentID,
			BlockID:    req.DocLink.BlockID,
			BlockText:  req.DocLink.BlockText,
		}
	}

	t, err := h.svc.CreateTask(r.Context(), au.ID, in)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, t)
}

func (h *Handler) UpdateTask(w http.ResponseWriter, r *http.Request) {
	au, _ := auth.UserFromContext(r.Context())
	taskID, err := uuid.Parse(r.PathValue("taskId"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "ID task tidak valid")
		return
	}
	var req struct {
		Title           *string         `json:"title"`
		DescriptionJSON json.RawMessage `json:"description_json"`
		DescriptionText *string         `json:"description_text"`
		DescriptionMD   *string         `json:"description_md"`
		StatusID        *uuid.UUID      `json:"status_id"`
		SprintID        *uuid.UUID      `json:"sprint_id"`
		ClearSprint     bool            `json:"clear_sprint"`
		Priority        *string         `json:"priority"`
		StoryPoints     *int            `json:"story_points"`
		TShirtSize      string          `json:"tshirt_size"`
		ClearPoints     bool            `json:"clear_points"`
		Position        *float64        `json:"position"`
		AssigneeID      *uuid.UUID      `json:"assignee_id"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Format JSON tidak valid")
		return
	}
	if req.StoryPoints == nil && req.TShirtSize != "" {
		if pts, ok := ParseStoryPointInput(req.TShirtSize); ok {
			req.StoryPoints = &pts
		}
	}
	t, err := h.svc.UpdateTask(r.Context(), taskID, au.ID, UpdateTaskInput{
		Title:           req.Title,
		DescriptionJSON: req.DescriptionJSON,
		DescriptionText: req.DescriptionText,
		DescriptionMD:   req.DescriptionMD,
		StatusID:        req.StatusID,
		SprintID:        req.SprintID,
		ClearSprint:     req.ClearSprint,
		Priority:        req.Priority,
		StoryPoints:     req.StoryPoints,
		ClearPoints:     req.ClearPoints,
		Position:        req.Position,
		AssigneeID:      req.AssigneeID,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, t)
}

func (h *Handler) DeleteTask(w http.ResponseWriter, r *http.Request) {
	au, _ := auth.UserFromContext(r.Context())
	taskID, err := uuid.Parse(r.PathValue("taskId"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "ID task tidak valid")
		return
	}
	if err := h.svc.SoftDeleteTask(r.Context(), taskID, au.ID); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) GetTaskByCode(w http.ResponseWriter, r *http.Request) {
	au, _ := auth.UserFromContext(r.Context())
	code := strings.TrimSpace(r.PathValue("code"))
	var (
		detail TaskDetail
		err    error
	)
	if taskID, parseErr := uuid.Parse(code); parseErr == nil {
		detail, err = h.svc.GetTaskByID(r.Context(), taskID, au.ID)
	} else {
		detail, err = h.svc.GetTaskByCode(r.Context(), code, au.ID)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	detail = normalizeTaskDetail(detail)
	if r.URL.Query().Get("format") == "md" {
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("# %s: %s\n\n", detail.Task.Code, detail.Task.Title))
		sb.WriteString(fmt.Sprintf("- **Prioritas**: %s\n", detail.Task.Priority))
		if detail.Task.StoryPoints != nil {
			sb.WriteString(fmt.Sprintf("- **Story Points**: %d\n", *detail.Task.StoryPoints))
		}
		sb.WriteString("\n## Deskripsi\n\n")
		sb.WriteString(detail.Task.DescriptionText + "\n\n")
		if len(detail.DocLinks) > 0 {
			sb.WriteString("## Dokumen Terkait\n\n")
			for _, l := range detail.DocLinks {
				status := "sinkron"
				if l.IsOrphaned {
					status = "orphaned"
				} else if l.IsOutOfSync {
					status = "out-of-sync"
				}
				sb.WriteString(fmt.Sprintf("- %s (Status: %s)\n", l.DocumentTitle, status))
			}
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(sb.String()))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, detail)
}

func (h *Handler) ListDocLinksForDocument(w http.ResponseWriter, r *http.Request) {
	au, _ := auth.UserFromContext(r.Context())
	docID, err := uuid.Parse(r.PathValue("docId"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "ID dokumen tidak valid")
		return
	}
	links, err := h.svc.ListDocLinksForDocument(r.Context(), docID, au.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if links == nil {
		links = []TaskDocLink{}
	}
	httpx.WriteJSON(w, http.StatusOK, links)
}

func (h *Handler) AddComment(w http.ResponseWriter, r *http.Request) {
	au, _ := auth.UserFromContext(r.Context())
	taskID, err := uuid.Parse(r.PathValue("taskId"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "ID task tidak valid")
		return
	}
	var req struct {
		ParentID         *uuid.UUID  `json:"parent_id"`
		Body             string      `json:"body"`
		MentionedUserIDs []uuid.UUID `json:"mentioned_user_ids"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil || strings.TrimSpace(req.Body) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "Isi komentar wajib diisi")
		return
	}
	c, err := h.svc.AddComment(r.Context(), taskID, au.ID, req.ParentID, req.Body, req.MentionedUserIDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, c)
}

func (h *Handler) ListSprints(w http.ResponseWriter, r *http.Request) {
	au, _ := auth.UserFromContext(r.Context())
	projID, err := uuid.Parse(r.PathValue("projectId"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "ID proyek tidak valid")
		return
	}
	list, err := h.svc.ListSprints(r.Context(), projID, au.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if list == nil {
		list = []Sprint{}
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (h *Handler) CreateSprint(w http.ResponseWriter, r *http.Request) {
	au, _ := auth.UserFromContext(r.Context())
	projID, err := uuid.Parse(r.PathValue("projectId"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "ID proyek tidak valid")
		return
	}
	var req struct {
		Name           string     `json:"name"`
		Goal           string     `json:"goal"`
		CapacityPoints int        `json:"capacity_points"`
		StartDate      *time.Time `json:"start_date"`
		EndDate        *time.Time `json:"end_date"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "Nama sprint wajib diisi")
		return
	}
	sp, err := h.svc.CreateSprint(r.Context(), projID, au.ID, req.Name, req.Goal, req.CapacityPoints, req.StartDate, req.EndDate)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, sp)
}

func (h *Handler) StartSprint(w http.ResponseWriter, r *http.Request) {
	au, _ := auth.UserFromContext(r.Context())
	sprintID, err := uuid.Parse(r.PathValue("sprintId"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "ID sprint tidak valid")
		return
	}
	sp, err := h.svc.StartSprint(r.Context(), sprintID, au.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, sp)
}

func (h *Handler) CompleteSprint(w http.ResponseWriter, r *http.Request) {
	au, _ := auth.UserFromContext(r.Context())
	sprintID, err := uuid.Parse(r.PathValue("sprintId"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "ID sprint tidak valid")
		return
	}
	var req struct {
		NextSprintID *uuid.UUID `json:"next_sprint_id"`
	}
	_ = httpx.DecodeJSON(r, &req)
	velocity, err := h.svc.CompleteSprint(r.Context(), sprintID, au.ID, req.NextSprintID)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"velocity": velocity})
}

func (h *Handler) ListSprintSnapshots(w http.ResponseWriter, r *http.Request) {
	au, _ := auth.UserFromContext(r.Context())
	sprintID, err := uuid.Parse(r.PathValue("sprintId"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "ID sprint tidak valid")
		return
	}
	snaps, err := h.svc.ListSprintSnapshots(r.Context(), sprintID, au.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if snaps == nil {
		snaps = []SprintSnapshot{}
	}
	httpx.WriteJSON(w, http.StatusOK, snaps)
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "Data tidak ditemukan")
	case errors.Is(err, auth.ErrForbidden):
		httpx.WriteError(w, http.StatusForbidden, "Akses ditolak")
	default:
		httpx.WriteError(w, http.StatusInternalServerError, "Terjadi kesalahan pada server")
	}
}
