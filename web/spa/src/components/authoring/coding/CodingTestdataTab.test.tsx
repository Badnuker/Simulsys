import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { authoringApi } from '../../../api/authoring';
import { LocaleProvider } from '../../../contexts/LocaleContext';
import { CodingTestdataTab } from './CodingTestdataTab';

const summary = {
  dataset_digest: 'digest', file_count: 1, total_bytes: 1,
  files: [{ path: 'case/a.in', size_bytes: 1, mode: '0644', sha256: 'hash' }],
  directories: ['case/empty'],
};

afterEach(() => vi.restoreAllMocks());

describe('dataset workspace', () => {
  it('navigates directories and creates a text file in the current folder', async () => {
    const upload = vi.fn().mockResolvedValue(true);
    render(<LocaleProvider><CodingTestdataTab problemId="p" dataset={summary} uploading={false} referencedFiles={new Set()} unpairedFiles={null} onTriggerArchiveUpload={() => {}} onUploadQuickFile={upload} onDatasetChanged={() => {}} onAutoPairFromDataset={() => {}} /></LocaleProvider>);
    fireEvent.click(screen.getByRole('button', { name: 'case/' }));
    expect(screen.getByRole('button', { name: 'empty/' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /快速添加文件|Quick Add File/ }));
    fireEvent.change(screen.getByPlaceholderText(/cases\/01.in/), { target: { value: 'new.txt' } });
    fireEvent.change(screen.getByPlaceholderText(/文件内容|File contents/), { target: { value: 'hello' } });
    fireEvent.click(screen.getByRole('button', { name: /上传并绑定|Upload & Bind/ }));
    await waitFor(() => expect(upload).toHaveBeenCalledWith('case/new.txt', 'hello'));
  });

  it('renames directories after confirmation and refreshes the workspace', async () => {
    vi.spyOn(window, 'prompt').mockReturnValue('renamed');
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    const change = vi.spyOn(authoringApi, 'changeDataset').mockResolvedValue({ draftVersion: 4, dataset: summary });
    vi.spyOn(authoringApi, 'getDatasetSummary').mockResolvedValue(summary);
    const updated = vi.fn();
    render(<LocaleProvider><CodingTestdataTab problemId="p" dataset={summary} uploading={false} referencedFiles={new Set()} unpairedFiles={null} onTriggerArchiveUpload={() => {}} onUploadQuickFile={async () => true} onDatasetChanged={updated} onAutoPairFromDataset={() => {}} /></LocaleProvider>);
    fireEvent.click(screen.getByRole('button', { name: /重命名|Rename/ }));
    await waitFor(() => expect(change).toHaveBeenCalledWith('p', { moves: [{ from: 'case', to: 'renamed' }] }));
    await waitFor(() => expect(updated).toHaveBeenCalledWith(4, summary));
  });
});
