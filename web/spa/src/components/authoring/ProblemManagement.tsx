import { useRef, useState } from 'react';
import { authoringApi } from '../../api/authoring';
import { useLocale } from '../../contexts/LocaleContext';
import type { ProblemAuthoringDetail, ProblemMaintainer, ProblemRevisionAuthor } from '../../types/api';
import { formatDateTime, shortId } from '../../utils/format';
import { ConfirmDialog, DialogClose, Sheet } from '../ui/Dialog';
import { PersistentError, Toast } from '../ui/Feedback';
import { Menu, MenuItem } from '../ui/Menu';

interface Props {
  problem: ProblemAuthoringDetail;
  revisions: ProblemRevisionAuthor[] | null;
  onRevisions: (revisions: ProblemRevisionAuthor[]) => void;
  onDiscard: (deleted: boolean) => void;
}

interface Confirmation {
  title: string;
  description: string;
  label: string;
  commit: () => Promise<void>;
}

export function ProblemManagement({ problem, revisions, onRevisions, onDiscard }: Props) {
  const { locale, t } = useLocale();
  const menu = useRef<HTMLButtonElement>(null);
  const sheetClose = useRef<HTMLButtonElement>(null);
  const confirmationFocus = useRef<HTMLButtonElement>(null);
  const [drawer, setDrawer] = useState<'history' | 'maintainers'>();
  const [maintainers, setMaintainers] = useState<ProblemMaintainer[]>();
  const [userId, setUserId] = useState('');
  const [confirmation, setConfirmation] = useState<Confirmation>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string>();
  const discardLabel = t(problem.latest_revision_id ? 'authoring.revertDraft' : 'authoring.deleteDraft');

  async function run(commit: () => Promise<void>) {
    setError(null);
    setNotice(undefined);
    setBusy(true);
    try {
      await commit();
      if (confirmation) {
        // A successful action removes its trigger; cancellation still returns to it.
        confirmationFocus.current = sheetClose.current;
        setConfirmation(undefined);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setBusy(false);
    }
  }

  function confirmRevision(revision: ProblemRevisionAuthor, remove: boolean) {
    const label = t(remove ? 'authoring.deleteRevision' : 'authoring.archiveRevision');
    setConfirmation({
      title: label + ' · v' + revision.revision_no,
      description: t(remove ? 'authoring.deleteRisk' : 'authoring.archiveRisk'),
      label,
      commit: async () => {
        if (remove) {
          await authoringApi.deleteRevision(problem.id, revision.id);
          onRevisions(revisions!.filter(item => item.id !== revision.id));
          setNotice(t('authoring.revisionDeleted'));
        } else {
          const result = await authoringApi.archiveRevision(problem.id, revision.id);
          onRevisions(revisions!.map(item => item.id === revision.id ? result.revision : item));
          setNotice(t('authoring.archived'));
        }
      },
    });
  }

  function loadMaintainers() {
    void run(async () => {
      const result = await authoringApi.listMaintainers(problem.id);
      setMaintainers(result.maintainers ?? []);
    });
  }

  function grant() {
    void run(async () => {
      const result = await authoringApi.grantMaintainer(problem.id, userId.trim());
      setUserId('');
      setMaintainers(previous => [...(previous ?? []), result.maintainer]);
      setNotice(t('authoring.granted'));
    });
  }

  return <>
    <button type="button" className="btn btn-sm" onClick={() => {
      setError(null);
      setDrawer('history');
    }}>{t('authoring.revisionsBtn')}{revisions && ' (' + revisions.length + ')'}</button>
    <Menu trigger={<button ref={menu} className="btn btn-sm" type="button">{t('authoring.more')}</button>}>
      <MenuItem onSelect={() => {
        setDrawer('maintainers');
        loadMaintainers();
      }}>{t('authoring.maintainersBtn')}</MenuItem>
      <MenuItem danger onSelect={() => {
        setError(null);
        setConfirmation({
          title: problem.title || t('authoring.subjective.untitled'), label: discardLabel,
          description: t(problem.latest_revision_id ? 'authoring.confirmRevertDraft' : 'authoring.confirmDeleteDraft'),
          commit: async () => {
            const result = await authoringApi.discardDraft(problem.id, problem.latest_revision_id ?? null);
            onDiscard(result.deleted);
          },
        });
      }}>{discardLabel}</MenuItem>
    </Menu>
    <Sheet open={drawer === 'history'} title={t('authoring.revisionsTitle')} onClose={() => setDrawer(undefined)} busy={busy}>
      {revisions === null ? <PersistentError message={error ?? t('common.networkError')} onRetry={() => void run(async () => {
        const result = await authoringApi.listRevisions(problem.id);
        onRevisions(result.revisions ?? []);
      })} /> : revisions.length === 0 ? <span>{t('authoring.statusDraft')}</span> : revisions.map(r => (
        <article className="card card-pad" key={r.id}>
          <strong title={r.id}>v{r.revision_no} ({shortId(r.id)})</strong>{' '}
          <span className={r.archived_at ? 'badge' : 'badge badge-ok'}>
            {t(r.archived_at ? 'authoring.revisionArchived' : 'authoring.revisionActive')}
          </span>
          <div>{r.title}</div>
          <small>{formatDateTime(r.created_at, locale)}</small>
          <div className="ui-actions">
            {!r.archived_at && <button type="button" className="btn btn-sm" onClick={() => confirmRevision(r, false)}>{t('authoring.archiveRevision')}</button>}
            <button type="button" className="btn btn-sm" onClick={() => confirmRevision(r, true)}>{t('authoring.deleteRevision')}</button>
          </div>
        </article>
      ))}
      <DialogClose ref={sheetClose} type="button" className="btn">{t('authoring.close')}</DialogClose>
    </Sheet>
    <Sheet open={drawer === 'maintainers'} title={t('authoring.maintainersTitle')} returnFocus={menu}
      busy={busy} dirty={!!userId} onClose={() => { setUserId(''); setDrawer(undefined); }}>
      {!confirmation && <PersistentError message={error} onRetry={!maintainers ? loadMaintainers : undefined} />}
      <label>{t('authoring.maintainerUserIdPlaceholder')}
        <input className="input mono" value={userId} disabled={busy} onChange={e => setUserId(e.target.value)} />
      </label>
      <button type="button" className="btn btn-primary" disabled={!maintainers || !userId.trim() || busy} onClick={grant}>
        {t('authoring.grantMaintainer')}
      </button>
      {maintainers?.map(m => <article key={m.user_id}>
        <div className="mono">{m.user_id}</div>
        <small>{formatDateTime(m.created_at, locale)}</small>{' '}
        <button type="button" className="btn btn-xs" disabled={busy} onClick={() => setConfirmation({
          title: m.user_id, description: t('authoring.revokeRisk'), label: t('authoring.revokeMaintainer'),
          commit: async () => {
            await authoringApi.revokeMaintainer(problem.id, m.user_id);
            setMaintainers(maintainers.filter(item => item.user_id !== m.user_id));
            setNotice(t('authoring.revoked'));
          },
        })}>{t('authoring.revokeMaintainer')}</button>
      </article>)}
      <DialogClose ref={sheetClose} type="button" className="btn">{t('authoring.close')}</DialogClose>
    </Sheet>
    {confirmation && <ConfirmDialog open title={confirmation.title} description={confirmation.description}
      confirmLabel={confirmation.label} busy={busy} error={error} returnFocus={drawer ? confirmationFocus : menu}
      onClose={() => { confirmationFocus.current = null; setConfirmation(undefined); setError(null); }}
      onConfirm={() => void run(confirmation.commit)} />}
    {notice && <Toast message={notice} />}
  </>;
}
