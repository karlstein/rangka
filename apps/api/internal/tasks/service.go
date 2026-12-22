package tasks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rangka/api/internal/auth"
	"github.com/rangka/api/internal/docs"
	"github.com/rangka/api/internal/notifications"
	"github.com/rangka/api/internal/realtime"
	"github.com/redis/go-redis/v9"
)

var (
	ErrNotFound = errors.New("task tidak ditemukan")
)

type Task struct {
	ID              uuid.UUID       `json:"id"`
	ProjectID       uuid.UUID       `json:"project_id"`
	SprintID        *uuid.UUID      `json:"sprint_id"`
	ParentTaskID    *uuid.UUID      `json:"parent_task_id"`
	Code            string          `json:"code"`
	Title           string          `json:"title"`
	DescriptionJSON json.RawMessage `json:"description_json"`
	DescriptionText string          `json:"description_text"`
	StatusID        uuid.UUID       `json:"status_id"`
	Priority        string          `json:"priority"`
	StoryPoints     *int            `json:"story_points"`
	Position        float64         `json:"position"`
	AssigneeID      *uuid.UUID      `json:"assignee_id"`
	ReporterID      uuid.UUID       `json:"reporter_id"`
	DueDate         *time.Time      `json:"due_date"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	SubtaskPoints   int             `json:"subtask_points,omitempty"`
}

type TaskComment struct {
	ID               uuid.UUID   `json:"id"`
	TaskID           uuid.UUID   `json:"task_id"`
	ParentID         *uuid.UUID  `json:"parent_id"`
	AuthorID         uuid.UUID   `json:"author_id"`
	AuthorName       string      `json:"author_name,omitempty"`
	Body             string      `json:"body"`
	MentionedUserIDs []uuid.UUID `json:"mentioned_user_ids"`
	CreatedAt        time.Time   `json:"created_at"`
	UpdatedAt        time.Time   `json:"updated_at"`
}

type TaskDocLink struct {
	ID               uuid.UUID  `json:"id"`
	TaskID           uuid.UUID  `json:"task_id"`
	TaskCode         string     `json:"task_code,omitempty"`
	TaskTitle        string     `json:"task_title,omitempty"`
	DocumentID       uuid.UUID  `json:"document_id"`
	DocumentTitle    string     `json:"document_title,omitempty"`
	BlockID          *uuid.UUID `json:"block_id"`
	BlockContentHash *string    `json:"block_content_hash"`
	IsOutOfSync      bool       `json:"is_out_of_sync"`
	IsOrphaned       bool       `json:"is_orphaned"`
	CreatedAt        time.Time  `json:"created_at"`
}

type TaskActivity struct {
	ID        uuid.UUID       `json:"id"`
	TaskID    uuid.UUID       `json:"task_id"`
	ActorID   *uuid.UUID      `json:"actor_id"`
	ActorName string          `json:"actor_name,omitempty"`
	Action    string          `json:"action"`
	OldValue  json.RawMessage `json:"old_value"`
	NewValue  json.RawMessage `json:"new_value"`
	CreatedAt time.Time       `json:"created_at"`
}

type Sprint struct {
	ID             uuid.UUID  `json:"id"`
	ProjectID      uuid.UUID  `json:"project_id"`
	Name           string     `json:"name"`
	Goal           string     `json:"goal"`
	StartDate      *time.Time `json:"start_date"`
	EndDate        *time.Time `json:"end_date"`
	Status         string     `json:"status"`
	CapacityPoints int        `json:"capacity_points"`
	CreatedAt      time.Time  `json:"created_at"`
}

type SprintSnapshot struct {
	ID              uuid.UUID `json:"id"`
	SprintID        uuid.UUID `json:"sprint_id"`
	SnapshotDate    string    `json:"snapshot_date"`
	RemainingPoints int       `json:"remaining_points"`
	CompletedPoints int       `json:"completed_points"`
}

type Label struct {
	ID        uuid.UUID `json:"id"`
	ProjectID uuid.UUID `json:"project_id"`
	Name      string    `json:"name"`
	Color     string    `json:"color"`
}

type Service struct {
	pool     *pgxpool.Pool
	rdb      *redis.Client
	authSvc  *auth.Service
	notifSvc *notifications.Service
	hub      *realtime.Hub
}

func NewService(pool *pgxpool.Pool, rdb *redis.Client, authSvc *auth.Service, notifSvc *notifications.Service, hub *realtime.Hub) *Service {
	return &Service{pool: pool, rdb: rdb, authSvc: authSvc, notifSvc: notifSvc, hub: hub}
}

type CreateTaskInput struct {
	ProjectID       uuid.UUID
	SprintID        *uuid.UUID
	ParentTaskID    *uuid.UUID
	Title           string
	DescriptionJSON json.RawMessage
	DescriptionText string
	DescriptionMD   string
	StatusID        *uuid.UUID
	Priority        string
	StoryPoints     *int
	AssigneeID      *uuid.UUID
	DueDate         *time.Time
	DocLink         *struct {
		DocumentID uuid.UUID
		BlockID    *uuid.UUID
		BlockText  string
	}
}

func (s *Service) CreateTask(ctx context.Context, userID uuid.UUID, in CreateTaskInput) (Task, error) {
	if err := auth.RequireScope(ctx, auth.ScopeTasksWrite); err != nil {
		return Task{}, err
	}
	wsID, _, err := s.authSvc.RequireProjectRole(ctx, in.ProjectID, userID, "member")
	if err != nil {
		return Task{}, err
	}
	if in.Priority == "" {
		in.Priority = "medium"
	}
	if len(in.DescriptionJSON) == 0 {
		if strings.TrimSpace(in.DescriptionMD) != "" {
			converted, err := docs.MarkdownToTiptap(in.DescriptionMD)
			if err != nil {
				return Task{}, err
			}
			in.DescriptionJSON = converted
			if strings.TrimSpace(in.DescriptionText) == "" {
				in.DescriptionText = docs.ExtractPlainText(converted)
			}
		} else {
			in.DescriptionJSON = json.RawMessage(`{"type":"doc","content":[]}`)
		}
	} else if strings.TrimSpace(in.DescriptionText) == "" {
		in.DescriptionText = docs.ExtractPlainText(in.DescriptionJSON)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Task{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var projKey string
	var seq int
	err = tx.QueryRow(ctx, `
		UPDATE projects SET task_seq = task_seq + 1
		WHERE id = $1
		RETURNING key, task_seq
	`, in.ProjectID).Scan(&projKey, &seq)
	if err != nil {
		return Task{}, err
	}
	code := fmt.Sprintf("%s-%d", projKey, seq)

	var statusID uuid.UUID
	if in.StatusID != nil {
		statusID = *in.StatusID
	} else {
		err = tx.QueryRow(ctx, `
			SELECT id FROM project_statuses
			WHERE project_id = $1
			ORDER BY position ASC LIMIT 1
		`, in.ProjectID).Scan(&statusID)
		if err != nil {
			return Task{}, err
		}
	}

	var maxPos float64
	_ = tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(position), 0) FROM tasks WHERE project_id = $1 AND status_id = $2 AND deleted_at IS NULL
	`, in.ProjectID, statusID).Scan(&maxPos)

	var t Task
	err = tx.QueryRow(ctx, `
		INSERT INTO tasks (project_id, sprint_id, parent_task_id, code, title, description_json, description_text,
		                   status_id, priority, story_points, position, assignee_id, reporter_id, due_date)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING id, project_id, sprint_id, parent_task_id, code, title, description_json, description_text,
		          status_id, priority, story_points, position, assignee_id, reporter_id, due_date, created_at, updated_at
	`, in.ProjectID, in.SprintID, in.ParentTaskID, code, in.Title, in.DescriptionJSON, in.DescriptionText,
		statusID, in.Priority, in.StoryPoints, maxPos+1000, in.AssigneeID, userID, in.DueDate).Scan(
		&t.ID, &t.ProjectID, &t.SprintID, &t.ParentTaskID, &t.Code, &t.Title, &t.DescriptionJSON, &t.DescriptionText,
		&t.StatusID, &t.Priority, &t.StoryPoints, &t.Position, &t.AssigneeID, &t.ReporterID, &t.DueDate, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return Task{}, err
	}

	if in.DocLink != nil {
		var hashHex string
		if in.DocLink.BlockID != nil && strings.TrimSpace(in.DocLink.BlockText) == "" {
			var docContent json.RawMessage
			if err := tx.QueryRow(ctx, `SELECT content_json FROM documents WHERE id = $1 AND deleted_at IS NULL`, in.DocLink.DocumentID).Scan(&docContent); err == nil {
				hashes := docs.ExtractBlockHashes(docContent)
				if h, ok := hashes[in.DocLink.BlockID.String()]; ok {
					hashHex = h
				}
			}
		}
		if hashHex == "" {
			sum := sha256.Sum256([]byte(strings.TrimSpace(in.DocLink.BlockText)))
			hashHex = hex.EncodeToString(sum[:])
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO task_doc_links (task_id, document_id, block_id, block_content_hash)
			VALUES ($1, $2, $3, $4)
		`, t.ID, in.DocLink.DocumentID, in.DocLink.BlockID, hashHex)
		if err != nil {
			return Task{}, err
		}
	}

	_, _ = tx.Exec(ctx, `
		INSERT INTO task_activities (task_id, actor_id, action, new_value)
		VALUES ($1, $2, 'created', $3)
	`, t.ID, userID, mustJSON(map[string]any{"code": t.Code, "title": t.Title}))

	if err := tx.Commit(ctx); err != nil {
		return Task{}, err
	}

	if in.AssigneeID != nil && *in.AssigneeID != userID && s.notifSvc != nil {
		_, _ = s.notifSvc.Create(ctx, wsID, *in.AssigneeID, "task_assigned",
			fmt.Sprintf("Task baru ditugaskan: %s", t.Code), t.Title, "task", t.ID)
	}
	if s.hub != nil {
		s.hub.Publish(ctx, realtime.Event{
			WorkspaceID: wsID,
			ProjectID:   t.ProjectID,
			Type:        "task.created",
			Payload:     t,
		})
	}
	return t, nil
}

func (s *Service) ListTasks(ctx context.Context, projectID, userID uuid.UUID) ([]Task, error) {
	if err := auth.RequireScope(ctx, auth.ScopeTasksRead); err != nil {
		return nil, err
	}
	if _, _, err := s.authSvc.RequireProjectRole(ctx, projectID, userID, "viewer"); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, project_id, sprint_id, parent_task_id, code, title, description_json, description_text,
		       status_id, priority, story_points, position, assignee_id, reporter_id, due_date, created_at, updated_at
		FROM tasks
		WHERE project_id = $1 AND deleted_at IS NULL
		ORDER BY position ASC, created_at ASC
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Task
	subSums := make(map[uuid.UUID]int)
	for rows.Next() {
		var t Task
		if err := rows.Scan(
			&t.ID, &t.ProjectID, &t.SprintID, &t.ParentTaskID, &t.Code, &t.Title, &t.DescriptionJSON, &t.DescriptionText,
			&t.StatusID, &t.Priority, &t.StoryPoints, &t.Position, &t.AssigneeID, &t.ReporterID, &t.DueDate, &t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if t.ParentTaskID != nil && t.StoryPoints != nil {
			subSums[*t.ParentTaskID] += *t.StoryPoints
		}
		out = append(out, t)
	}
	for i := range out {
		if pts, ok := subSums[out[i].ID]; ok {
			out[i].SubtaskPoints = pts
		}
	}
	return out, rows.Err()
}

type UpdateTaskInput struct {
	Title           *string
	DescriptionJSON json.RawMessage
	DescriptionText *string
	DescriptionMD   *string
	StatusID        *uuid.UUID
	SprintID        *uuid.UUID
	ClearSprint     bool
	Priority        *string
	StoryPoints     *int
	ClearPoints     bool
	Position        *float64
	AssigneeID      *uuid.UUID
}

func (s *Service) UpdateTask(ctx context.Context, taskID, userID uuid.UUID, in UpdateTaskInput) (Task, error) {
	if err := auth.RequireScope(ctx, auth.ScopeTasksWrite); err != nil {
		return Task{}, err
	}
	var cur Task
	err := s.pool.QueryRow(ctx, `
		SELECT id, project_id, sprint_id, parent_task_id, code, title, description_json, description_text,
		       status_id, priority, story_points, position, assignee_id, reporter_id, due_date, created_at, updated_at
		FROM tasks WHERE id = $1 AND deleted_at IS NULL
	`, taskID).Scan(
		&cur.ID, &cur.ProjectID, &cur.SprintID, &cur.ParentTaskID, &cur.Code, &cur.Title, &cur.DescriptionJSON, &cur.DescriptionText,
		&cur.StatusID, &cur.Priority, &cur.StoryPoints, &cur.Position, &cur.AssigneeID, &cur.ReporterID, &cur.DueDate, &cur.CreatedAt, &cur.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Task{}, ErrNotFound
		}
		return Task{}, err
	}
	wsID, _, err := s.authSvc.RequireProjectRole(ctx, cur.ProjectID, userID, "member")
	if err != nil {
		return Task{}, err
	}

	title := cur.Title
	if in.Title != nil {
		title = *in.Title
	}
	descJSON := cur.DescriptionJSON
	descText := cur.DescriptionText
	if len(in.DescriptionJSON) > 0 {
		descJSON = in.DescriptionJSON
		if in.DescriptionText != nil {
			descText = *in.DescriptionText
		} else {
			descText = docs.ExtractPlainText(descJSON)
		}
	} else if in.DescriptionMD != nil {
		converted, err := docs.MarkdownToTiptap(*in.DescriptionMD)
		if err != nil {
			return Task{}, err
		}
		descJSON = converted
		if in.DescriptionText != nil {
			descText = *in.DescriptionText
		} else {
			descText = docs.ExtractPlainText(converted)
		}
	} else if in.DescriptionText != nil {
		descText = *in.DescriptionText
	}
	statusID := cur.StatusID
	if in.StatusID != nil {
		statusID = *in.StatusID
	}
	sprintID := cur.SprintID
	if in.ClearSprint {
		sprintID = nil
	} else if in.SprintID != nil {
		sprintID = in.SprintID
	}
	priority := cur.Priority
	if in.Priority != nil {
		priority = *in.Priority
	}
	storyPoints := cur.StoryPoints
	if in.ClearPoints {
		storyPoints = nil
	} else if in.StoryPoints != nil {
		storyPoints = in.StoryPoints
	}
	pos := cur.Position
	if in.Position != nil {
		pos = *in.Position
	}
	assigneeID := cur.AssigneeID
	if in.AssigneeID != nil {
		assigneeID = in.AssigneeID
	}

	var updated Task
	err = s.pool.QueryRow(ctx, `
		UPDATE tasks
		SET title = $1, description_json = $2, description_text = $3, status_id = $4, sprint_id = $5,
		    priority = $6, story_points = $7, position = $8, assignee_id = $9, updated_at = NOW()
		WHERE id = $10
		RETURNING id, project_id, sprint_id, parent_task_id, code, title, description_json, description_text,
		          status_id, priority, story_points, position, assignee_id, reporter_id, due_date, created_at, updated_at
	`, title, descJSON, descText, statusID, sprintID, priority, storyPoints, pos, assigneeID, taskID).Scan(
		&updated.ID, &updated.ProjectID, &updated.SprintID, &updated.ParentTaskID, &updated.Code, &updated.Title, &updated.DescriptionJSON, &updated.DescriptionText,
		&updated.StatusID, &updated.Priority, &updated.StoryPoints, &updated.Position, &updated.AssigneeID, &updated.ReporterID, &updated.DueDate, &updated.CreatedAt, &updated.UpdatedAt,
	)
	if err != nil {
		return Task{}, err
	}

	if cur.StatusID != updated.StatusID {
		_, _ = s.pool.Exec(ctx, `
			INSERT INTO task_activities (task_id, actor_id, action, old_value, new_value)
			VALUES ($1, $2, 'status_changed', $3, $4)
		`, updated.ID, userID, mustJSON(map[string]any{"status_id": cur.StatusID}), mustJSON(map[string]any{"status_id": updated.StatusID}))
	}
	if !intPtrEqual(cur.StoryPoints, updated.StoryPoints) {
		_, _ = s.pool.Exec(ctx, `
			INSERT INTO task_activities (task_id, actor_id, action, old_value, new_value)
			VALUES ($1, $2, 'story_points_changed', $3, $4)
		`, updated.ID, userID, mustJSON(map[string]any{"story_points": cur.StoryPoints}), mustJSON(map[string]any{"story_points": updated.StoryPoints}))
	}

	if s.hub != nil {
		s.hub.Publish(ctx, realtime.Event{
			WorkspaceID: wsID,
			ProjectID:   updated.ProjectID,
			Type:        "task.updated",
			Payload:     updated,
		})
	}
	return updated, nil
}

func (s *Service) SoftDeleteTask(ctx context.Context, taskID, userID uuid.UUID) error {
	if err := auth.RequireScope(ctx, auth.ScopeTasksWrite); err != nil {
		return err
	}
	var projID uuid.UUID
	if err := s.pool.QueryRow(ctx, `SELECT project_id FROM tasks WHERE id = $1 AND deleted_at IS NULL`, taskID).Scan(&projID); err != nil {
		return ErrNotFound
	}
	if _, _, err := s.authSvc.RequireProjectRole(ctx, projID, userID, "member"); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `UPDATE tasks SET deleted_at = NOW() WHERE id = $1`, taskID)
	return err
}

type TaskDetail struct {
	Task       Task           `json:"task"`
	DocLinks   []TaskDocLink  `json:"doc_links"`
	Activities []TaskActivity `json:"activities"`
	Comments   []TaskComment  `json:"comments"`
}

func normalizeTaskDetail(detail TaskDetail) TaskDetail {
	if detail.DocLinks == nil {
		detail.DocLinks = []TaskDocLink{}
	}
	if detail.Activities == nil {
		detail.Activities = []TaskActivity{}
	}
	if detail.Comments == nil {
		detail.Comments = []TaskComment{}
	}
	return detail
}

func (s *Service) buildTaskDetail(ctx context.Context, t Task) TaskDetail {
	links, _ := s.ListDocLinksForTask(ctx, t.ID)
	acts, _ := s.ListActivities(ctx, t.ID)
	comments, _ := s.ListComments(ctx, t.ID)
	return normalizeTaskDetail(TaskDetail{
		Task:       t,
		DocLinks:   links,
		Activities: acts,
		Comments:   comments,
	})
}

func (s *Service) GetTaskByID(ctx context.Context, taskID, userID uuid.UUID) (TaskDetail, error) {
	if err := auth.RequireScope(ctx, auth.ScopeTasksRead); err != nil {
		return TaskDetail{}, err
	}
	var t Task
	var wsID uuid.UUID
	err := s.pool.QueryRow(ctx, `
		SELECT t.id, t.project_id, t.sprint_id, t.parent_task_id, t.code, t.title, t.description_json, t.description_text,
		       t.status_id, t.priority, t.story_points, t.position, t.assignee_id, t.reporter_id, t.due_date, t.created_at, t.updated_at,
		       p.workspace_id
		FROM tasks t
		JOIN projects p ON p.id = t.project_id
		WHERE t.id = $1 AND t.deleted_at IS NULL AND p.deleted_at IS NULL
	`, taskID).Scan(
		&t.ID, &t.ProjectID, &t.SprintID, &t.ParentTaskID, &t.Code, &t.Title, &t.DescriptionJSON, &t.DescriptionText,
		&t.StatusID, &t.Priority, &t.StoryPoints, &t.Position, &t.AssigneeID, &t.ReporterID, &t.DueDate, &t.CreatedAt, &t.UpdatedAt,
		&wsID,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TaskDetail{}, ErrNotFound
		}
		return TaskDetail{}, err
	}
	if _, err := s.authSvc.RequireRole(ctx, wsID, userID, "viewer"); err != nil {
		return TaskDetail{}, err
	}

	return s.buildTaskDetail(ctx, t), nil
}

func (s *Service) GetTaskByCode(ctx context.Context, code string, userID uuid.UUID) (TaskDetail, error) {
	if err := auth.RequireScope(ctx, auth.ScopeTasksRead); err != nil {
		return TaskDetail{}, err
	}
	var t Task
	var wsID uuid.UUID
	err := s.pool.QueryRow(ctx, `
		SELECT t.id, t.project_id, t.sprint_id, t.parent_task_id, t.code, t.title, t.description_json, t.description_text,
		       t.status_id, t.priority, t.story_points, t.position, t.assignee_id, t.reporter_id, t.due_date, t.created_at, t.updated_at,
		       p.workspace_id
		FROM tasks t
		JOIN projects p ON p.id = t.project_id
		WHERE UPPER(t.code) = UPPER($1) AND t.deleted_at IS NULL AND p.deleted_at IS NULL
		ORDER BY EXISTS (
			SELECT 1 FROM workspace_members wm
			WHERE wm.workspace_id = p.workspace_id AND wm.user_id = $2
		) DESC, t.created_at DESC
		LIMIT 1
	`, code, userID).Scan(
		&t.ID, &t.ProjectID, &t.SprintID, &t.ParentTaskID, &t.Code, &t.Title, &t.DescriptionJSON, &t.DescriptionText,
		&t.StatusID, &t.Priority, &t.StoryPoints, &t.Position, &t.AssigneeID, &t.ReporterID, &t.DueDate, &t.CreatedAt, &t.UpdatedAt,
		&wsID,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TaskDetail{}, ErrNotFound
		}
		return TaskDetail{}, err
	}
	if _, err := s.authSvc.RequireRole(ctx, wsID, userID, "viewer"); err != nil {
		return TaskDetail{}, err
	}

	return s.buildTaskDetail(ctx, t), nil
}

func (s *Service) ListDocLinksForTask(ctx context.Context, taskID uuid.UUID) ([]TaskDocLink, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT l.id, l.task_id, t.code, t.title, l.document_id, d.title, l.block_id, l.block_content_hash, l.is_out_of_sync, l.is_orphaned, l.created_at
		FROM task_doc_links l
		JOIN tasks t ON t.id = l.task_id
		JOIN documents d ON d.id = l.document_id
		WHERE l.task_id = $1
		ORDER BY l.created_at DESC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TaskDocLink, 0)
	for rows.Next() {
		var l TaskDocLink
		if err := rows.Scan(&l.ID, &l.TaskID, &l.TaskCode, &l.TaskTitle, &l.DocumentID, &l.DocumentTitle, &l.BlockID, &l.BlockContentHash, &l.IsOutOfSync, &l.IsOrphaned, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Service) ListDocLinksForDocument(ctx context.Context, docID, userID uuid.UUID) ([]TaskDocLink, error) {
	if err := auth.RequireAnyScope(ctx, auth.ScopeDocsRead, auth.ScopeTasksRead); err != nil {
		return nil, err
	}
	var wsID uuid.UUID
	if err := s.pool.QueryRow(ctx, `SELECT workspace_id FROM documents WHERE id = $1`, docID).Scan(&wsID); err != nil {
		return nil, ErrNotFound
	}
	if _, err := s.authSvc.RequireRole(ctx, wsID, userID, "viewer"); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT l.id, l.task_id, t.code, t.title, l.document_id, d.title, l.block_id, l.block_content_hash, l.is_out_of_sync, l.is_orphaned, l.created_at
		FROM task_doc_links l
		JOIN tasks t ON t.id = l.task_id
		JOIN documents d ON d.id = l.document_id
		WHERE l.document_id = $1 AND t.deleted_at IS NULL
		ORDER BY l.created_at DESC
	`, docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TaskDocLink, 0)
	for rows.Next() {
		var l TaskDocLink
		if err := rows.Scan(&l.ID, &l.TaskID, &l.TaskCode, &l.TaskTitle, &l.DocumentID, &l.DocumentTitle, &l.BlockID, &l.BlockContentHash, &l.IsOutOfSync, &l.IsOrphaned, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Service) ListActivities(ctx context.Context, taskID uuid.UUID) ([]TaskActivity, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.id, a.task_id, a.actor_id, COALESCE(u.name, 'Sistem'), a.action, a.old_value, a.new_value, a.created_at
		FROM task_activities a
		LEFT JOIN users u ON u.id = a.actor_id
		WHERE a.task_id = $1
		ORDER BY a.created_at DESC
		LIMIT 50
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TaskActivity, 0)
	for rows.Next() {
		var a TaskActivity
		if err := rows.Scan(&a.ID, &a.TaskID, &a.ActorID, &a.ActorName, &a.Action, &a.OldValue, &a.NewValue, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Service) ListComments(ctx context.Context, taskID uuid.UUID) ([]TaskComment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT c.id, c.task_id, c.parent_id, c.author_id, u.name, c.body, c.mentioned_user_ids, c.created_at, c.updated_at
		FROM task_comments c
		JOIN users u ON u.id = c.author_id
		WHERE c.task_id = $1 AND c.deleted_at IS NULL
		ORDER BY c.created_at ASC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TaskComment, 0)
	for rows.Next() {
		var c TaskComment
		if err := rows.Scan(&c.ID, &c.TaskID, &c.ParentID, &c.AuthorID, &c.AuthorName, &c.Body, &c.MentionedUserIDs, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) AddComment(ctx context.Context, taskID, userID uuid.UUID, parentID *uuid.UUID, body string, mentions []uuid.UUID) (TaskComment, error) {
	if err := auth.RequireScope(ctx, auth.ScopeTasksWrite); err != nil {
		return TaskComment{}, err
	}
	var projID uuid.UUID
	var code string
	if err := s.pool.QueryRow(ctx, `SELECT project_id, code FROM tasks WHERE id = $1 AND deleted_at IS NULL`, taskID).Scan(&projID, &code); err != nil {
		return TaskComment{}, ErrNotFound
	}
	wsID, _, err := s.authSvc.RequireProjectRole(ctx, projID, userID, "member")
	if err != nil {
		return TaskComment{}, err
	}
	if mentions == nil {
		mentions = []uuid.UUID{}
	}
	var c TaskComment
	err = s.pool.QueryRow(ctx, `
		INSERT INTO task_comments (task_id, parent_id, author_id, body, mentioned_user_ids)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, task_id, parent_id, author_id, body, mentioned_user_ids, created_at, updated_at
	`, taskID, parentID, userID, body, mentions).Scan(
		&c.ID, &c.TaskID, &c.ParentID, &c.AuthorID, &c.Body, &c.MentionedUserIDs, &c.CreatedAt, &c.UpdatedAt,
	)
	if err == nil && s.notifSvc != nil {
		for _, mID := range mentions {
			if mID != userID {
				_, _ = s.notifSvc.Create(ctx, wsID, mID, "mention",
					fmt.Sprintf("Anda disebut di komentar %s", code), body, "task", taskID)
			}
		}
	}
	return c, err
}

// Sprint operations
func (s *Service) ListSprints(ctx context.Context, projectID, userID uuid.UUID) ([]Sprint, error) {
	if err := auth.RequireAnyScope(ctx, auth.ScopeSprintsRead, auth.ScopeTasksRead); err != nil {
		return nil, err
	}
	if _, _, err := s.authSvc.RequireProjectRole(ctx, projectID, userID, "viewer"); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, project_id, name, goal, start_date, end_date, status, capacity_points, created_at
		FROM sprints WHERE project_id = $1 ORDER BY created_at DESC
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Sprint
	for rows.Next() {
		var sp Sprint
		if err := rows.Scan(&sp.ID, &sp.ProjectID, &sp.Name, &sp.Goal, &sp.StartDate, &sp.EndDate, &sp.Status, &sp.CapacityPoints, &sp.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

func (s *Service) CreateSprint(ctx context.Context, projectID, userID uuid.UUID, name, goal string, capacity int, startDate, endDate *time.Time) (Sprint, error) {
	if err := auth.RequireScope(ctx, auth.ScopeSprintsWrite); err != nil {
		return Sprint{}, err
	}
	if _, _, err := s.authSvc.RequireProjectRole(ctx, projectID, userID, "member"); err != nil {
		return Sprint{}, err
	}
	var sp Sprint
	err := s.pool.QueryRow(ctx, `
		INSERT INTO sprints (project_id, name, goal, start_date, end_date, capacity_points)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, project_id, name, goal, start_date, end_date, status, capacity_points, created_at
	`, projectID, name, goal, startDate, endDate, capacity).Scan(
		&sp.ID, &sp.ProjectID, &sp.Name, &sp.Goal, &sp.StartDate, &sp.EndDate, &sp.Status, &sp.CapacityPoints, &sp.CreatedAt,
	)
	return sp, err
}

func (s *Service) StartSprint(ctx context.Context, sprintID, userID uuid.UUID) (Sprint, error) {
	if err := auth.RequireScope(ctx, auth.ScopeSprintsWrite); err != nil {
		return Sprint{}, err
	}
	var projID uuid.UUID
	if err := s.pool.QueryRow(ctx, `SELECT project_id FROM sprints WHERE id = $1`, sprintID).Scan(&projID); err != nil {
		return Sprint{}, ErrNotFound
	}
	if _, _, err := s.authSvc.RequireProjectRole(ctx, projID, userID, "member"); err != nil {
		return Sprint{}, err
	}
	var sp Sprint
	err := s.pool.QueryRow(ctx, `
		UPDATE sprints SET status = 'active', start_date = COALESCE(start_date, CURRENT_DATE), updated_at = NOW()
		WHERE id = $1
		RETURNING id, project_id, name, goal, start_date, end_date, status, capacity_points, created_at
	`, sprintID).Scan(&sp.ID, &sp.ProjectID, &sp.Name, &sp.Goal, &sp.StartDate, &sp.EndDate, &sp.Status, &sp.CapacityPoints, &sp.CreatedAt)
	return sp, err
}

// CompleteSprint closes the sprint, calculates Velocity (done story points),
// and moves incomplete tasks to nextSprintID (or NULL = Backlog).
func (s *Service) CompleteSprint(ctx context.Context, sprintID, userID uuid.UUID, nextSprintID *uuid.UUID) (int, error) {
	if err := auth.RequireScope(ctx, auth.ScopeSprintsWrite); err != nil {
		return 0, err
	}
	var projID uuid.UUID
	if err := s.pool.QueryRow(ctx, `SELECT project_id FROM sprints WHERE id = $1`, sprintID).Scan(&projID); err != nil {
		return 0, ErrNotFound
	}
	if _, _, err := s.authSvc.RequireProjectRole(ctx, projID, userID, "member"); err != nil {
		return 0, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var velocity int
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(t.story_points), 0)
		FROM tasks t
		JOIN project_statuses ps ON ps.id = t.status_id
		WHERE t.sprint_id = $1 AND t.deleted_at IS NULL AND ps.category = 'done'
	`, sprintID).Scan(&velocity)
	if err != nil {
		return 0, err
	}

	_, err = tx.Exec(ctx, `
		UPDATE tasks t
		SET sprint_id = $1, updated_at = NOW()
		FROM project_statuses ps
		WHERE t.status_id = ps.id AND t.sprint_id = $2 AND t.deleted_at IS NULL AND ps.category NOT IN ('done', 'canceled')
	`, nextSprintID, sprintID)
	if err != nil {
		return 0, err
	}

	_, err = tx.Exec(ctx, `UPDATE sprints SET status = 'completed', end_date = COALESCE(end_date, CURRENT_DATE), updated_at = NOW() WHERE id = $1`, sprintID)
	if err != nil {
		return 0, err
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return velocity, nil
}

func (s *Service) ListSprintSnapshots(ctx context.Context, sprintID, userID uuid.UUID) ([]SprintSnapshot, error) {
	if err := auth.RequireAnyScope(ctx, auth.ScopeSprintsRead, auth.ScopeTasksRead); err != nil {
		return nil, err
	}
	var projID uuid.UUID
	if err := s.pool.QueryRow(ctx, `SELECT project_id FROM sprints WHERE id = $1`, sprintID).Scan(&projID); err != nil {
		return nil, ErrNotFound
	}
	if _, _, err := s.authSvc.RequireProjectRole(ctx, projID, userID, "viewer"); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, sprint_id, snapshot_date::text, remaining_points, completed_points
		FROM sprint_daily_snapshots
		WHERE sprint_id = $1
		ORDER BY snapshot_date ASC
	`, sprintID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SprintSnapshot
	for rows.Next() {
		var sn SprintSnapshot
		if err := rows.Scan(&sn.ID, &sn.SprintID, &sn.SnapshotDate, &sn.RemainingPoints, &sn.CompletedPoints); err != nil {
			return nil, err
		}
		out = append(out, sn)
	}
	return out, rows.Err()
}

// RecordDailySnapshots captures remaining & completed story points for all active sprints.
func (s *Service) RecordDailySnapshots(ctx context.Context) error {
	if s.rdb != nil {
		ok, err := s.rdb.SetNX(ctx, "lock:sprints:daily_snapshot:"+time.Now().Format("2006-01-02"), "1", 23*time.Hour).Result()
		if err != nil || !ok {
			return nil
		}
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO sprint_daily_snapshots (sprint_id, snapshot_date, remaining_points, completed_points)
		SELECT
			s.id,
			CURRENT_DATE,
			COALESCE(SUM(CASE WHEN ps.category NOT IN ('done', 'canceled') THEN COALESCE(t.story_points, 0) ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN ps.category = 'done' THEN COALESCE(t.story_points, 0) ELSE 0 END), 0)
		FROM sprints s
		LEFT JOIN tasks t ON t.sprint_id = s.id AND t.deleted_at IS NULL
		LEFT JOIN project_statuses ps ON ps.id = t.status_id
		WHERE s.status = 'active'
		GROUP BY s.id
		ON CONFLICT (sprint_id, snapshot_date) DO UPDATE
		SET remaining_points = EXCLUDED.remaining_points, completed_points = EXCLUDED.completed_points
	`)
	return err
}

func (s *Service) StartSprintSnapshotScheduler(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.RecordDailySnapshots(ctx); err != nil {
					log.Printf("sprint snapshot scheduler error: %v", err)
				}
			}
		}
	}()
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func intPtrEqual(a, b *int) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}
