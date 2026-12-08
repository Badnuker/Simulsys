import { useLocale } from '../../contexts/LocaleContext';
import type { DatasetSummaryView, PluginListItem } from '../../types/api';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';

export interface ChecklistItem {
  id: string;
  label: string;
  completed: boolean;
  onClick?: () => void;
}

interface FirstPublishChecklistProps {
  statementMd: string;
  configErrors: SchemaValidationError[];
  jsonError: string | null;
  dataset: DatasetSummaryView | null;
  activePlugin: PluginListItem | null;
  onNavigateToStatement: () => void;
  onNavigateToConfig: () => void;
  onNavigateToDataset: () => void;
  onNavigateToPreview: () => void;
}

function requiresDataset(plugin: PluginListItem | null): boolean {
  if (!plugin) return false;
  
  // Plugins with staged_dag execution mode typically require datasets
  if (plugin.execution_mode === 'staged_dag') {
    const schema = plugin.manifest?.problem_config_schema;
    if (schema && typeof schema === 'object' && 'properties' in schema) {
      const props = schema.properties as Record<string, unknown>;
      // Check for common dataset-requiring properties
      return !!(props.cases || props.checker || props.interactor || props.extra_compile_files);
    }
    return true; // Default to requiring dataset for staged_dag
  }
  
  return false;
}

export function FirstPublishChecklist({
  statementMd,
  configErrors,
  jsonError,
  dataset,
  activePlugin,
  onNavigateToStatement,
  onNavigateToConfig,
  onNavigateToDataset,
  onNavigateToPreview,
}: FirstPublishChecklistProps) {
  const { t } = useLocale();

  const hasStatement = statementMd.trim().length > 0;
  const hasValidConfig = !jsonError && configErrors.length === 0;
  const needsDataset = requiresDataset(activePlugin);
  const hasDataset = dataset && dataset.file_count > 0;

  const items: ChecklistItem[] = [
    {
      id: 'statement',
      label: t('authoring.checklistStatement'),
      completed: hasStatement,
      onClick: onNavigateToStatement,
    },
    {
      id: 'config',
      label: t('authoring.checklistConfig'),
      completed: hasValidConfig,
      onClick: onNavigateToConfig,
    },
  ];

  if (needsDataset) {
    items.push({
      id: 'dataset',
      label: t('authoring.checklistDataset'),
      completed: !!hasDataset,
      onClick: onNavigateToDataset,
    });
  }

  items.push({
    id: 'preview',
    label: t('authoring.checklistPreview'),
    completed: hasStatement && hasValidConfig,
    onClick: onNavigateToPreview,
  });

  const allCompleted = items.every((item) => item.completed);
  const incompleteTasks = items.filter((item) => !item.completed);

  if (allCompleted) {
    return (
      <div
        className="card"
        style={{ padding: '12px 14px', backgroundColor: 'var(--bg-success-soft)' }}
        data-testid="publish-checklist-complete"
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
          <span style={{ fontSize: '16px' }}>✓</span>
          <span style={{ fontSize: '13px', fontWeight: 600 }}>
            {t('authoring.checklistAllComplete')}
          </span>
        </div>
      </div>
    );
  }

  return (
    <div className="card" data-testid="publish-checklist">
      <div className="card-head">
        <strong>{t('authoring.checklistTitle')}</strong>
        <span className="badge badge-warn">
          {incompleteTasks.length} {t('authoring.checklistRemaining')}
        </span>
      </div>
      <div style={{ padding: '12px 14px' }}>
        <ul style={{ margin: 0, padding: 0, listStyle: 'none', display: 'flex', flexDirection: 'column', gap: '8px' }}>
          {items.map((item) => (
            <li key={item.id}>
              <button
                type="button"
                onClick={item.onClick}
                data-testid={`checklist-item-${item.id}`}
                style={{
                  all: 'unset',
                  display: 'flex',
                  alignItems: 'center',
                  gap: '10px',
                  cursor: 'pointer',
                  padding: '6px 8px',
                  borderRadius: 'var(--radius-sm)',
                  width: '100%',
                  boxSizing: 'border-box',
                }}
                onMouseEnter={(e) => {
                  e.currentTarget.style.backgroundColor = 'var(--bg-hover)';
                }}
                onMouseLeave={(e) => {
                  e.currentTarget.style.backgroundColor = 'transparent';
                }}
              >
                <span
                  style={{
                    display: 'inline-flex',
                    alignItems: 'center',
                    justifyContent: 'center',
                    width: '18px',
                    height: '18px',
                    borderRadius: '3px',
                    border: item.completed ? 'none' : '2px solid var(--border)',
                    backgroundColor: item.completed ? 'var(--accent)' : 'transparent',
                    color: item.completed ? 'white' : 'transparent',
                    fontSize: '12px',
                    fontWeight: 700,
                    flexShrink: 0,
                  }}
                >
                  {item.completed ? '✓' : ''}
                </span>
                <span
                  style={{
                    fontSize: '13px',
                    color: item.completed ? 'var(--text-soft)' : 'var(--text)',
                    textDecoration: item.completed ? 'line-through' : 'none',
                  }}
                >
                  {item.label}
                </span>
              </button>
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}
