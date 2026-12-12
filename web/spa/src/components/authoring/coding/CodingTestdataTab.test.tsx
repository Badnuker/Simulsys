import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { authoringApi } from '../../../api/authoring';
import { LocaleProvider } from '../../../contexts/LocaleContext';
import { CodingTestdataTab } from './CodingTestdataTab';

vi.mock('../../../api/authoring', () => ({ authoringApi: { readDatasetFile: vi.fn() } }));

const files = [{ path: 'cases/1.in', size_bytes: 6, mode: '0644', sha256: 'sha' }];

describe('read-only coding archive preview', () => {
  it('previews the original bytes for a case that has not yet been renumbered on disk', async () => {
    vi.mocked(authoringApi.readDatasetFile).mockResolvedValueOnce({ content_base64: btoa('source') });
    render(<LocaleProvider><CodingTestdataTab problemId="p" datasetDigest="saved" files={files} caseSources={[3]} uploading={false} onTriggerArchiveUpload={() => {}} /></LocaleProvider>);
    fireEvent.click(screen.getByRole('button', { name: 'cases/' }));
    fireEvent.click(screen.getByRole('button', { name: '1.in' }));
    const preview = await screen.findByRole('textbox', { name: 'cases/1.in' });
    expect(preview).toHaveValue('source');
    expect(preview).toHaveAttribute('readonly');
    expect(authoringApi.readDatasetFile).toHaveBeenCalledWith('p', 'cases/3.in', 'saved');
  });

  it('keeps a binary file out of the text preview', async () => {
    vi.mocked(authoringApi.readDatasetFile).mockResolvedValueOnce({ content_base64: btoa('\0') });
    render(<LocaleProvider><CodingTestdataTab problemId="p" files={files} uploading={false} onTriggerArchiveUpload={() => {}} /></LocaleProvider>);
    fireEvent.click(screen.getByRole('button', { name: 'cases/' }));
    fireEvent.click(screen.getByRole('button', { name: '1.in' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('此文件不是文本');
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
  });
});
