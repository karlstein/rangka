import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { TaskDetailDrawer } from '../TaskDetailDrawer';
import type { ProjectStatus, TaskItem } from '../../../types/global';

describe('TaskDetailDrawer', () => {
  it('renders task details safely without crashing', () => {
    const task: TaskItem = {
      id: '11111111-1111-1111-1111-111111111111',
      project_id: '22222222-2222-2222-2222-222222222222',
      code: 'RGK-1',
      title: 'Perbaiki kartu task',
      description_json: { type: 'doc', content: [] },
      description_text: '',
      status_id: '33333333-3333-3333-3333-333333333333',
      priority: 'medium',
      story_points: 3,
      position: 1000,
      reporter_id: '44444444-4444-4444-4444-444444444444',
      created_at: '2026-12-18T00:00:00Z',
      updated_at: '2026-12-18T00:00:00Z',
    };

    const statuses: ProjectStatus[] = [
      {
        id: '33333333-3333-3333-3333-333333333333',
        project_id: '22222222-2222-2222-2222-222222222222',
        name: 'Todo',
        slug: 'todo',
        category: 'todo',
        position: 0,
        color: '#64748b',
      },
    ];

    const html = renderToStaticMarkup(
      <TaskDetailDrawer
        task={task}
        scale="tshirt"
        statuses={statuses}
        onClose={() => undefined}
        onUpdated={() => undefined}
      />,
    );

    expect(html).toContain('RGK-1');
    expect(html).toContain('Perbaiki kartu task');
    expect(html).toContain('Memuat detail task...');
  });
});
