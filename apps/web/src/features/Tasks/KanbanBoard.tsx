import { useCallback, useEffect, useState } from 'react';
import {
  DndContext,
  PointerSensor,
  useDroppable,
  useSensor,
  useSensors,
  type DragEndEvent,
} from '@dnd-kit/core';
import { useDraggable } from '@dnd-kit/core';
import { LayoutGrid, List, Plus } from 'lucide-react';
import { apiFetch } from '../../lib/api';
import { computeColumnTotals, formatStoryPoints } from '../../lib/storyPoints';
import type { Project, ProjectStatus, TaskItem, TaskPriority } from '../../types/global';
import { TaskDetailDrawer } from './TaskDetailDrawer';

function DraggableTaskCard({
  task,
  project,
  onClick,
}: {
  task: TaskItem;
  project: Project;
  onClick: () => void;
}) {
  const { attributes, listeners, setNodeRef, transform, isDragging } = useDraggable({
    id: task.id,
  });

  const style = transform
    ? { transform: `translate3d(${transform.x}px, ${transform.y}px, 0)` }
    : undefined;

  return (
    <div
      ref={setNodeRef}
      style={style}
      {...listeners}
      {...attributes}
      onClick={onClick}
      onKeyDown={(e) => {
        listeners?.onKeyDown?.(e);
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault();
          onClick();
        }
      }}
      className={`cursor-pointer rounded-lg border border-slate-200 bg-white p-3 shadow-xs hover:border-blue-300 ${
        isDragging ? 'opacity-60 ring-2 ring-blue-500' : ''
      }`}
    >
      <div className="flex items-center justify-between text-[11px] text-slate-500">
        <span className="font-semibold text-slate-700">{task.code}</span>
        <span className="rounded bg-slate-100 px-1.5 py-0.5 font-medium text-slate-700">
          {formatStoryPoints(task.story_points, project.story_point_scale)}
        </span>
      </div>
      <p className="mt-1.5 text-sm font-medium text-slate-900">{task.title}</p>
      <div className="mt-2 flex items-center justify-between text-[11px]">
        <span className="rounded bg-slate-100 px-1.5 py-0.5 uppercase text-slate-600">
          {task.priority}
        </span>
      </div>
    </div>
  );
}

function DroppableColumn({
  status,
  tasks,
  project,
  onSelectTask,
}: {
  status: ProjectStatus;
  tasks: TaskItem[];
  project: Project;
  onSelectTask: (t: TaskItem) => void;
}) {
  const { setNodeRef, isOver } = useDroppable({ id: status.id });
  const { count, totalPoints } = computeColumnTotals(tasks, status.id);

  return (
    <div
      ref={setNodeRef}
      className={`flex min-h-[420px] w-72 shrink-0 flex-col rounded-xl border bg-slate-100/80 p-3 ${
        isOver ? 'border-blue-400 bg-blue-50/40' : 'border-slate-200'
      }`}
    >
      <div className="mb-3 flex items-center justify-between">
        <div className="flex items-center gap-2">
          <span
            className="h-2.5 w-2.5 rounded-full"
            style={{ backgroundColor: status.color }}
          />
          <h3 className="text-xs font-bold uppercase tracking-wide text-slate-700">
            {status.name}
          </h3>
        </div>
        <span className="text-xs font-medium text-slate-500">
          {count} &bull; {totalPoints} pt
        </span>
      </div>

      <div className="space-y-2.5">
        {tasks
          .filter((t) => t.status_id === status.id)
          .map((t) => (
            <DraggableTaskCard
              key={t.id}
              task={t}
              project={project}
              onClick={() => onSelectTask(t)}
            />
          ))}
      </div>
    </div>
  );
}

export interface KanbanBoardProps {
  project: Project;
  statusRefreshSignal?: number;
  pendingDocLink?: { docId: string; blockId: string; blockText: string } | null;
  onClearPendingDocLink?: () => void;
}

export function KanbanBoard({
  project,
  statusRefreshSignal,
  pendingDocLink,
  onClearPendingDocLink,
}: KanbanBoardProps) {
  const [statuses, setStatuses] = useState<ProjectStatus[]>([]);
  const [tasks, setTasks] = useState<TaskItem[]>([]);
  const [viewMode, setViewMode] = useState<'kanban' | 'list'>('kanban');
  const [selectedTask, setSelectedTask] = useState<TaskItem | null>(null);
  const [showCreate, setShowCreate] = useState(Boolean(pendingDocLink));
  const [title, setTitle] = useState(pendingDocLink ? pendingDocLink.blockText.slice(0, 80) : '');
  const [priority, setPriority] = useState<TaskPriority>('medium');
  const [points, setPoints] = useState<string>('');

  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 6 } }),
  );

  const loadBoard = useCallback(async () => {
    const [stList, taskRes] = await Promise.all([
      apiFetch<ProjectStatus[]>(`/api/v1/projects/${project.id}/statuses`),
      apiFetch<{ tasks: TaskItem[] }>(`/api/v1/projects/${project.id}/tasks`),
    ]);
    setStatuses(stList);
    setTasks(taskRes.tasks);
  }, [project.id]);

  useEffect(() => {
    void loadBoard();
  }, [loadBoard, statusRefreshSignal]);

  useEffect(() => {
    if (pendingDocLink) {
      setShowCreate(true);
      setTitle(pendingDocLink.blockText.slice(0, 80));
    }
  }, [pendingDocLink]);

  const handleDragEnd = async (event: DragEndEvent) => {
    const { active, over } = event;
    if (!over) return;
    const taskId = String(active.id);
    const targetStatusId = String(over.id);
    const current = tasks.find((t) => t.id === taskId);
    if (!current || current.status_id === targetStatusId) return;

    // Optimistic update
    const prevTasks = tasks;
    setTasks((prev) =>
      prev.map((t) => (t.id === taskId ? { ...t, status_id: targetStatusId } : t)),
    );
    try {
      await apiFetch(`/api/v1/tasks/${taskId}`, {
        method: 'PATCH',
        body: JSON.stringify({ status_id: targetStatusId }),
      });
    } catch {
      setTasks(prevTasks);
    }
  };

  const handleCreateTask = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!title.trim()) return;
    const created = await apiFetch<TaskItem>(`/api/v1/projects/${project.id}/tasks`, {
      method: 'POST',
      body: JSON.stringify({
        title: title.trim(),
        priority,
        story_points: points ? Number(points) : null,
        description_text: pendingDocLink ? pendingDocLink.blockText : '',
        doc_link: pendingDocLink
          ? {
              document_id: pendingDocLink.docId,
              block_id: pendingDocLink.blockId,
              block_text: pendingDocLink.blockText,
            }
          : undefined,
      }),
    });
    setTasks((prev) => [...prev, created]);
    setTitle('');
    setPoints('');
    setShowCreate(false);
    onClearPendingDocLink?.();
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => setViewMode('kanban')}
            className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium ${
              viewMode === 'kanban'
                ? 'bg-slate-900 text-white'
                : 'border border-slate-300 bg-white text-slate-700'
            }`}
          >
            <LayoutGrid className="h-3.5 w-3.5" />
            Papan Kanban
          </button>
          <button
            type="button"
            onClick={() => setViewMode('list')}
            className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium ${
              viewMode === 'list'
                ? 'bg-slate-900 text-white'
                : 'border border-slate-300 bg-white text-slate-700'
            }`}
          >
            <List className="h-3.5 w-3.5" />
            Daftar Tugas
          </button>
        </div>

        <button
          type="button"
          onClick={() => setShowCreate((v) => !v)}
          className="inline-flex items-center gap-1.5 rounded-lg bg-blue-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-blue-700"
        >
          <Plus className="h-3.5 w-3.5" />
          Buat Task
        </button>
      </div>

      {showCreate && (
        <form
          onSubmit={(e) => void handleCreateTask(e)}
          className="grid grid-cols-1 gap-3 rounded-xl border border-slate-200 bg-white p-4 shadow-xs sm:grid-cols-4"
        >
          <input
            type="text"
            required
            placeholder="Judul task..."
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            className="rounded-lg border border-slate-300 px-3 py-2 text-sm sm:col-span-2"
          />
          <select
            value={priority}
            onChange={(e) => setPriority(e.target.value as TaskPriority)}
            className="rounded-lg border border-slate-300 px-3 py-2 text-sm"
          >
            <option value="urgent">Mendesak</option>
            <option value="high">Tinggi</option>
            <option value="medium">Sedang</option>
            <option value="low">Rendah</option>
          </select>
          <div className="flex gap-2">
            <input
              type="number"
              min={0}
              placeholder="Poin"
              value={points}
              onChange={(e) => setPoints(e.target.value)}
              className="w-24 rounded-lg border border-slate-300 px-3 py-2 text-sm"
            />
            <button
              type="submit"
              className="flex-1 rounded-lg bg-blue-600 px-3 py-2 text-sm font-medium text-white hover:bg-blue-700"
            >
              Simpan
            </button>
          </div>
          {pendingDocLink && (
            <p className="text-xs text-indigo-700 sm:col-span-4">
              Akan ditautkan otomatis ke blok PRD ({pendingDocLink.blockId.slice(0, 8)}).
            </p>
          )}
        </form>
      )}

      {viewMode === 'kanban' ? (
        <DndContext sensors={sensors} onDragEnd={(e) => void handleDragEnd(e)}>
          <div className="flex gap-4 overflow-x-auto pb-4">
            {statuses.map((st) => (
              <DroppableColumn
                key={st.id}
                status={st}
                tasks={tasks}
                project={project}
                onSelectTask={setSelectedTask}
              />
            ))}
          </div>
        </DndContext>
      ) : (
        <div className="overflow-hidden rounded-xl border border-slate-200 bg-white">
          <table className="w-full text-left text-sm">
            <thead className="border-b bg-slate-50 text-xs uppercase text-slate-500">
              <tr>
                <th className="px-4 py-3">Kode</th>
                <th className="px-4 py-3">Judul</th>
                <th className="px-4 py-3">Status</th>
                <th className="px-4 py-3">Prioritas</th>
                <th className="px-4 py-3">Poin</th>
              </tr>
            </thead>
            <tbody className="divide-y">
              {tasks.map((t) => {
                const st = statuses.find((s) => s.id === t.status_id);
                return (
                  <tr
                    key={t.id}
                    onClick={() => setSelectedTask(t)}
                    className="cursor-pointer hover:bg-slate-50"
                  >
                    <td className="px-4 py-3 font-semibold text-slate-700">{t.code}</td>
                    <td className="px-4 py-3 text-slate-900">{t.title}</td>
                    <td className="px-4 py-3 text-xs">{st?.name ?? '-'}</td>
                    <td className="px-4 py-3 text-xs uppercase">{t.priority}</td>
                    <td className="px-4 py-3 text-xs">
                      {formatStoryPoints(t.story_points, project.story_point_scale)}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {selectedTask && (
        <TaskDetailDrawer
          task={selectedTask}
          scale={project.story_point_scale}
          statuses={statuses}
          onClose={() => setSelectedTask(null)}
          onUpdated={(updated) => {
            setSelectedTask(updated);
            setTasks((prev) => prev.map((t) => (t.id === updated.id ? updated : t)));
          }}
        />
      )}
    </div>
  );
}
