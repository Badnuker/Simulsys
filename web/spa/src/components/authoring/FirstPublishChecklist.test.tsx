import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { LocaleProvider } from '../../contexts/LocaleContext';
import type { DatasetSummaryView, PluginListItem } from '../../types/api';
import { FirstPublishChecklist } from './FirstPublishChecklist';

const mockPlugin: PluginListItem = {
  id: 'plugin-1',
  plugin_id: 'plugin.oi_coding',
  version: '1.0.0',
  major_version: 1,
  plugin_api_version: 'v1',
  execution_mode: 'staged_dag',
  enabled: true,
  manifest: {
    plugin_id: 'plugin.oi_coding',
    version: '1.0.0',
    problem_config_schema: {
      type: 'object',
      properties: {
        cases: { type: 'array' },
      },
    },
  },
  created_at: '2024-01-01T00:00:00Z',
  updated_at: '2024-01-01T00:00:00Z',
};

const mockDataset: DatasetSummaryView = {
  dataset_digest: 'abc123',
  file_count: 5,
  total_bytes: 1024,
  files: [],
};

function renderWithLocale(ui: React.ReactElement) {
  return render(<LocaleProvider>{ui}</LocaleProvider>);
}

describe('FirstPublishChecklist', () => {
  it('shows incomplete checklist when items are missing', () => {
    const onNavigateToStatement = vi.fn();
    const onNavigateToConfig = vi.fn();
    const onNavigateToDataset = vi.fn();
    const onNavigateToPreview = vi.fn();

    renderWithLocale(
      <FirstPublishChecklist
        statementMd=""
        configErrors={[]}
        jsonError={null}
        dataset={null}
        activePlugin={mockPlugin}
        onNavigateToStatement={onNavigateToStatement}
        onNavigateToConfig={onNavigateToConfig}
        onNavigateToDataset={onNavigateToDataset}
        onNavigateToPreview={onNavigateToPreview}
      />,
    );

    expect(screen.getByTestId('publish-checklist')).toBeInTheDocument();
    expect(screen.queryByTestId('publish-checklist-complete')).not.toBeInTheDocument();

    // Should show dataset item for staged_dag plugin
    expect(screen.getByTestId('checklist-item-statement')).toBeInTheDocument();
    expect(screen.getByTestId('checklist-item-config')).toBeInTheDocument();
    expect(screen.getByTestId('checklist-item-dataset')).toBeInTheDocument();
    expect(screen.getByTestId('checklist-item-preview')).toBeInTheDocument();
  });

  it('shows complete checklist when all items are done', () => {
    const onNavigateToStatement = vi.fn();
    const onNavigateToConfig = vi.fn();
    const onNavigateToDataset = vi.fn();
    const onNavigateToPreview = vi.fn();

    renderWithLocale(
      <FirstPublishChecklist
        statementMd="# Problem Statement"
        configErrors={[]}
        jsonError={null}
        dataset={mockDataset}
        activePlugin={mockPlugin}
        onNavigateToStatement={onNavigateToStatement}
        onNavigateToConfig={onNavigateToConfig}
        onNavigateToDataset={onNavigateToDataset}
        onNavigateToPreview={onNavigateToPreview}
      />,
    );

    expect(screen.getByTestId('publish-checklist-complete')).toBeInTheDocument();
    expect(screen.queryByTestId('publish-checklist')).not.toBeInTheDocument();
  });

  it('calls navigation handlers when checklist items are clicked', () => {
    const onNavigateToStatement = vi.fn();
    const onNavigateToConfig = vi.fn();
    const onNavigateToDataset = vi.fn();
    const onNavigateToPreview = vi.fn();

    renderWithLocale(
      <FirstPublishChecklist
        statementMd=""
        configErrors={[]}
        jsonError={null}
        dataset={null}
        activePlugin={mockPlugin}
        onNavigateToStatement={onNavigateToStatement}
        onNavigateToConfig={onNavigateToConfig}
        onNavigateToDataset={onNavigateToDataset}
        onNavigateToPreview={onNavigateToPreview}
      />,
    );

    fireEvent.click(screen.getByTestId('checklist-item-statement'));
    expect(onNavigateToStatement).toHaveBeenCalledOnce();

    fireEvent.click(screen.getByTestId('checklist-item-config'));
    expect(onNavigateToConfig).toHaveBeenCalledOnce();

    fireEvent.click(screen.getByTestId('checklist-item-dataset'));
    expect(onNavigateToDataset).toHaveBeenCalledOnce();

    fireEvent.click(screen.getByTestId('checklist-item-preview'));
    expect(onNavigateToPreview).toHaveBeenCalledOnce();
  });

  it('does not show dataset item for plugins that do not require dataset', () => {
    const pluginWithoutDataset: PluginListItem = {
      ...mockPlugin,
      execution_mode: 'single_shot',
      manifest: {
        ...mockPlugin.manifest,
        problem_config_schema: {
          type: 'object',
          properties: {},
        },
      },
    };

    renderWithLocale(
      <FirstPublishChecklist
        statementMd=""
        configErrors={[]}
        jsonError={null}
        dataset={null}
        activePlugin={pluginWithoutDataset}
        onNavigateToStatement={vi.fn()}
        onNavigateToConfig={vi.fn()}
        onNavigateToDataset={vi.fn()}
        onNavigateToPreview={vi.fn()}
      />,
    );

    expect(screen.getByTestId('checklist-item-statement')).toBeInTheDocument();
    expect(screen.getByTestId('checklist-item-config')).toBeInTheDocument();
    expect(screen.queryByTestId('checklist-item-dataset')).not.toBeInTheDocument();
    expect(screen.getByTestId('checklist-item-preview')).toBeInTheDocument();
  });

  it('marks config as incomplete when there are validation errors', () => {
    renderWithLocale(
      <FirstPublishChecklist
        statementMd="# Statement"
        configErrors={[{ path: '/title', field: 'title', message: 'Required', keyword: 'required' }]}
        jsonError={null}
        dataset={mockDataset}
        activePlugin={mockPlugin}
        onNavigateToStatement={vi.fn()}
        onNavigateToConfig={vi.fn()}
        onNavigateToDataset={vi.fn()}
        onNavigateToPreview={vi.fn()}
      />,
    );

    expect(screen.getByTestId('publish-checklist')).toBeInTheDocument();
    expect(screen.queryByTestId('publish-checklist-complete')).not.toBeInTheDocument();
  });

  it('marks config as incomplete when there is JSON error', () => {
    renderWithLocale(
      <FirstPublishChecklist
        statementMd="# Statement"
        configErrors={[]}
        jsonError="Invalid JSON"
        dataset={mockDataset}
        activePlugin={mockPlugin}
        onNavigateToStatement={vi.fn()}
        onNavigateToConfig={vi.fn()}
        onNavigateToDataset={vi.fn()}
        onNavigateToPreview={vi.fn()}
      />,
    );

    expect(screen.getByTestId('publish-checklist')).toBeInTheDocument();
    expect(screen.queryByTestId('publish-checklist-complete')).not.toBeInTheDocument();
  });
});
