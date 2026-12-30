import { useEffect, useMemo, useState, type Dispatch, type SetStateAction } from 'react';
import { Link } from 'react-router-dom';
import { assessmentsApi } from '../api/assessments';
import { ApiError } from '../api/client';
import { problemsApi } from '../api/problems';
import { ResourceRow } from '../components/common/ResourceRow';
import { ConfirmDialog, Dialog, DialogClose, Sheet } from '../components/ui/Dialog';
import { PersistentError } from '../components/ui/Feedback';
import { SubmissionResultCells } from '../components/widgets/SubmissionResult';
import { assessmentReportUrl } from '../components/widgets/EvaluationHistory';
import { useAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';
import type { TranslationKey } from '../i18n';
import type {
  AssessmentItem, AssessmentItemScore, AssessmentMember, AssessmentRole, AssessmentSummary,
  ProblemSummary, RejudgeBatchView, SubmissionView,
} from '../types/api';
import { shortId, verdictBadgeClass } from '../utils/format';

interface Props {
  tab: 'manage' | 'members' | 'gradebook';
  assessment: AssessmentSummary;
  items: AssessmentItem[];
  setAssessment: (assessment: AssessmentSummary) => void;
  setItems: Dispatch<SetStateAction<AssessmentItem[]>>;
  refresh: () => Promise<void>;
  onRevoked: () => void;
  notify: (message: string | null) => void;
}

// Keep failed writes in their originating dialog. A failed refresh must never replay a write.
function useAction({ onRevoked, notify }: Props) {
  const { t } = useLocale();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  async function run(write: () => Promise<void>, message: string, done: () => void) {
    if (busy) return;
    setBusy(true);
    setError(undefined);
    notify(null);
    try {
      await write();
      notify(message);
      done();
    } catch (err) {
      if (err instanceof ApiError && err.status === 403) onRevoked();
      else setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally { setBusy(false); }
  }
  return { busy, error, run, reset: () => setError(undefined) };
}

type Dataset = { problems: ProblemSummary[] } | { members: AssessmentMember[] } |
  { scores: AssessmentItemScore[]; submissions: SubmissionView[]; after?: string | null };

async function load(tab: Props['tab'], id: string): Promise<Dataset> {
  if (tab === 'manage') return { problems: (await problemsApi.list()).problems ?? [] };
  if (tab === 'members') return { members: (await assessmentsApi.listMembers(id)).members ?? [] };
  const [grades, page] = await Promise.all([assessmentsApi.getGradebook(id), assessmentsApi.listSubmissions(id)]);
  return { scores: grades.scores ?? [], submissions: page.submissions ?? [], after: page.next_cursor };
}

export function AssessmentManagement(props: Props) {
  const { t } = useLocale();
  const [data, setData] = useState<Dataset>();
  const [batch, setBatch] = useState<RejudgeBatchView>();
  const [failed, setFailed] = useState(false);
  const [reload, setReload] = useState(0);
  const { tab, assessment: { id }, onRevoked } = props;
  useEffect(() => {
    let active = true;
    setFailed(false);
    void load(tab, id).then(result => { if (active) setData(result); }, err => {
      if (!active) return;
      if (err instanceof ApiError && [403, 404].includes(err.status)) onRevoked();
      else setFailed(true);
    });
    return () => { active = false; };
  }, [id, tab, reload, onRevoked]);
  const retry = () => {
    // A new first page invalidates all appended pages and any outstanding cursor reads.
    setData(undefined);
    setReload(n => n + 1);
  };
  if (failed) return <PersistentError message={t('common.unknownError')} onRetry={retry} />;
  if (!data) return <div className="card card-pad">{t('common.loading')}</div>;
  if ('problems' in data) return <Items {...props} problems={data.problems} />;
  if ('members' in data) return <Members {...props} members={data.members} />;
  return <Gradebook {...props} {...data} batch={batch} setBatch={setBatch} reload={retry} />;
}

function Items(props: Props & { problems: ProblemSummary[] }) {
  const { t } = useLocale();
  const { items, problems } = props;
  const byId = useMemo(() => new Map(problems.map(p => [p.id, p])), [problems]);
  const [editing, edit] = useState<AssessmentItem | 'add' | 'settings'>();
  return <section className="card">
    <div className="card-head subjective-row">
      <strong>{t('assessments.colItem')} · {items.length}</strong>
      <div className="subjective-row">
        <button className="btn btn-sm" type="button" onClick={() => edit('settings')}>{t('assessments.settings')}</button>
        <button className="btn btn-sm btn-primary" type="button" onClick={() => edit('add')}>{t('assessments.addItemSubmit')}</button>
      </div>
    </div>
    {!items.length ? <div className="card-pad">{t('assessments.itemsEmpty')}</div> : <table className="tbl">
      <thead><tr><th>#</th><th>{t('assessments.colItem')}</th><th>{t('assessments.addItemMaxPoints')}</th>
        <th>{t('assessments.shuffleItemsLabel')}</th><th>{t('assessments.shuffleOptionsLabel')}</th></tr></thead>
      <tbody>{items.map(item => {
        const problem = byId.get(item.problem_id);
        return <ResourceRow key={item.id}>
          <td className="mono">{item.ordinal}</td>
          <td><button type="button" data-row-link title={item.problem_id} onClick={event => {
            // A delegated row click does not focus the button that will reopen this sheet.
            event.currentTarget.focus({ preventScroll: true });
            edit(item);
          }}>
            {problem?.slug && <span className="mono">{problem.slug} · </span>}{problem?.title || shortId(item.problem_id)}
          </button></td>
          <td className="mono">{item.max_points}</td>
          {policies.map(key => <td key={key}>{t(item.policy_overrides?.[key] == null ? 'assessments.overrideInherit'
            : item.policy_overrides[key] ? 'assessments.overrideEnabled' : 'assessments.overrideDisabled')}</td>)}
        </ResourceRow>;
      })}</tbody>
    </table>}
    {editing && <PolicySheet {...props} editing={editing} onClose={() => edit(undefined)} />}
  </section>;
}

const policies = ['shuffle_items', 'shuffle_options'] as const;

function PolicySheet(props: Props & { problems: ProblemSummary[]; editing: AssessmentItem | 'add' | 'settings'; onClose: () => void }) {
  const { t } = useLocale();
  const { editing, assessment, setAssessment, setItems, problems, refresh, onClose } = props;
  const item = typeof editing === 'object' ? editing : undefined;
  const options = useMemo(() => problems.filter(problem => problem.latest_revision_id), [problems]);
  const [dirty, setDirty] = useState(false);
  const [invalid, setInvalid] = useState(false);
  const { run, busy, error } = useAction(props);
  const title = t(item ? 'assessments.itemSettings' : editing === 'settings' ? 'assessments.settings' : 'assessments.addItemTitle');
  const saveLabel = t(item ? 'assessments.saveItem' : editing === 'settings' ? 'assessments.saveShufflePolicy' : 'assessments.addItemSubmit');

  function save(form: HTMLFormElement) {
    const data = new FormData(form);
    if (editing === 'settings') {
      return run(async () => {
        const result = await assessmentsApi.update(assessment.id, {
          shuffle_items: data.has('shuffle_items'), shuffle_options: data.has('shuffle_options'),
        });
        setAssessment(result.assessment);
      }, t('assessments.shufflePolicySaved'), onClose);
    }
    let overrides = { ...item?.policy_overrides };
    const raw = String(data.get('overrides') ?? '').trim();
    if (raw) {
      try {
        const parsed = JSON.parse(raw);
        if (!parsed || Array.isArray(parsed) || typeof parsed !== 'object') throw new Error();
        overrides = parsed;
      } catch {
        setInvalid(true);
        form.querySelector('textarea')?.focus();
        return;
      }
    }
    for (const key of policies) {
      const value = data.get(key);
      if (value === 'inherit') delete overrides[key];
      else overrides[key] = value === 'on';
    }
    if (item) return run(async () => {
      const result = await assessmentsApi.updateItem(assessment.id, item.id, { policy_overrides: overrides });
      setItems(prev => prev.map(row => row.id === item.id ? { ...row, policy_overrides: result.item.policy_overrides } : row));
    }, t('assessments.shufflePolicySaved'), onClose);
    return run(async () => {
      await assessmentsApi.addItem(assessment.id, { problem_id: String(data.get('problem')), max_points: Number(data.get('points')),
        ordinal: Number(data.get('ordinal')), policy_overrides: overrides });
    }, t('assessments.itemAdded'), () => { onClose(); void refresh(); });
  }

  return <Sheet open title={title} dirty={dirty} busy={busy} onClose={onClose}>
    <form onSubmit={e => { e.preventDefault(); void save(e.currentTarget); }} onChange={() => setDirty(true)}
      onKeyDown={e => {
        if (!(e.ctrlKey || e.metaKey) || e.key.toLowerCase() !== 's' || e.nativeEvent.isComposing) return;
        e.preventDefault();
        if (editing !== 'add' && !busy && !e.repeat && dirty) e.currentTarget.requestSubmit();
      }}>
      <fieldset disabled={busy} className="grid gap-4 min-w-0">
        {editing === 'add' && <>
          <label>{t('assessments.addItemProblem')}
            <select name="problem" className="input" required>
              {options.map(p => <option key={p.id} value={p.id}>{p.slug} {p.title}</option>)}
            </select>
          </label>
          {!options.length && <p>{t('assessments.noProblems')}</p>}
          <div className="grid grid-cols-2 gap-3">
            <label>{t('assessments.addItemMaxPoints')}<input name="points" className="input mono" type="number" min="0.01" step="0.01" defaultValue="100" required /></label>
            <label>{t('assessments.addItemOrdinal')}<input name="ordinal" className="input mono" type="number" min="0" /></label>
          </div>
        </>}
        {item && <div>#{item.ordinal} · {problems.find(p => p.id === item.problem_id)?.title ?? item.problem_id}
          <div className="mono text-xs">{t('assessments.revision')}: {item.problem_revision_id}</div>
        </div>}
        {policies.map(key => {
          const value = item?.policy_overrides?.[key];
          const label = t(key === 'shuffle_items' ? 'assessments.shuffleItemsLabel' : 'assessments.shuffleOptionsLabel');
          return editing === 'settings' ? <label key={key} className="subjective-row">
            <input name={key} type="checkbox" defaultChecked={assessment[key]} /> {label}
          </label> : <label key={key}>{label}
            <select name={key} className="input" defaultValue={value == null ? 'inherit' : value ? 'on' : 'off'}>
              <option value="inherit">{t('assessments.overrideInherit')}</option>
              <option value="on">{t('assessments.overrideEnabled')}</option>
              <option value="off">{t('assessments.overrideDisabled')}</option>
            </select>
          </label>;
        })}
        <small>{t('assessments.shufflePolicyHint')}</small>
        {editing === 'add' && <label>{t('assessments.addItemOverrides')}
          <textarea name="overrides" className="input mono" rows={3} placeholder="{}" aria-invalid={invalid}
            aria-describedby={invalid ? 'item-policy-error' : undefined} onChange={() => setInvalid(false)} />
        </label>}
        <PersistentError id="item-policy-error" message={invalid ? t('assessments.invalidPolicy') : error ?? null} />
        <div className="ui-actions">
          <DialogClose type="button" className="btn">{t('common.cancel')}</DialogClose>
          <button type="submit" className="btn btn-primary" disabled={editing === 'add' ? !options.length : !dirty}>{saveLabel}</button>
        </div>
      </fieldset>
    </form>
  </Sheet>;
}

function Members(props: Props & { members: AssessmentMember[] }) {
  const { t } = useLocale();
  const { assessment, members, refresh } = props;
  const { run, busy, error, reset } = useAction(props);
  const [revoke, setRevoke] = useState<AssessmentMember>();
  const [grant, setGrant] = useState(false);
  const [id, setId] = useState('');
  const [role, setRole] = useState<AssessmentRole>('participant');
  const roleName = (r: AssessmentRole) => t(r === 'manager' ? 'assessments.roleManager'
    : r === 'grader' ? 'assessments.roleGrader' : 'assessments.roleParticipant');
  const close = () => {
    setRevoke(undefined);
    setGrant(false);
    setId('');
    setRole('participant');
    reset();
  };
  const done = () => { close(); void refresh(); };
  return <section className="card">
    <div className="card-head subjective-row">
      <strong>{t('assessments.tabMembers')} · {members.length}</strong>
      <button className="btn btn-sm btn-primary" type="button" onClick={() => setGrant(true)}>{t('assessments.grantBtn')}</button>
    </div>
    {!members.length ? <div className="card-pad">{t('assessments.membersEmpty')}</div> : <table className="tbl">
      <thead><tr><th>{t('assessments.memberUserId')}</th><th>{t('assessments.memberRole')}</th><th /></tr></thead>
      <tbody>{members.map(member => <tr key={member.user_id + ':' + member.role}>
        <td className="mono">{member.user_id}</td><td><span className="badge">{roleName(member.role)}</span></td>
        <td><button className="btn btn-sm" type="button" onClick={() => setRevoke(member)}>{t('assessments.revokeBtn')}</button></td>
      </tr>)}</tbody>
    </table>}
    {grant && <Dialog open title={t('assessments.grantMemberTitle')} dirty={!!id || role !== 'participant'} busy={busy} onClose={close}>
      <label>{t('assessments.memberUserId')}<input className="input mono" value={id} disabled={busy} onChange={e => setId(e.target.value)} /></label>
      <label>{t('assessments.memberRole')}
        <select className="input" value={role} disabled={busy} onChange={e => setRole(e.target.value as AssessmentRole)}>
          {(['participant', 'grader', 'manager'] as const).map(r => <option key={r} value={r}>{roleName(r)}</option>)}
        </select>
      </label>
      {id.trim() && role !== 'participant' && <div className="alert alert-warn">{t('assessments.grantRisk', { user: id.trim(), role: roleName(role) })}</div>}
      <PersistentError message={error ?? null} />
      <div className="ui-actions">
        <DialogClose className="btn" type="button" disabled={busy}>{t('common.cancel')}</DialogClose>
        <button type="button" className="btn btn-primary" disabled={busy || !id.trim()} onClick={() => void run(async () => {
          await assessmentsApi.grantMember(assessment.id, id.trim(), role);
        }, t('assessments.granted'), done)}>{t('assessments.grantBtn')}</button>
      </div>
    </Dialog>}
    {revoke && <ConfirmDialog open title={t('assessments.revokeBtn')} busy={busy} error={error} onClose={close}
      description={t('assessments.revokeRisk', { user: revoke.user_id, role: roleName(revoke.role) })}
      confirmLabel={t('assessments.revokeBtn')} onConfirm={() => void run(
        () => assessmentsApi.revokeMember(assessment.id, revoke.user_id, revoke.role), t('assessments.revoked'), done)} />}
  </section>;
}

function Gradebook(props: Props & {
  scores: AssessmentItemScore[]; submissions: SubmissionView[]; after?: string | null; reload: () => void;
  batch?: RejudgeBatchView; setBatch: (batch: RejudgeBatchView) => void;
}) {
  const { t } = useLocale();
  const { user } = useAuth();
  const { assessment, scores, submissions, reload, batch, setBatch } = props;
  const { run, busy, error, reset } = useAction(props);
  const [rebuild, setRebuild] = useState(false);
  const [target, setTarget] = useState<string>();
  const [force, setForce] = useState(false);
  const [reason, setReason] = useState('');
  const [invalid, setInvalid] = useState(false);
  const [extra, setExtra] = useState<SubmissionView[]>([]);
  const [after, setAfter] = useState(props.after);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState(false);
  const close = () => {
    setTarget(undefined);
    setRebuild(false);
    setForce(false);
    setReason('');
    setInvalid(false);
    reset();
  };
  const done = () => { close(); reload(); };
  const batchMode = target === 'batch';
  const action = t(batchMode ? 'assessments.batchRejudgeSubmit' : 'assessments.singleRejudgeBtn');
  async function rejudge() {
    if (!target) return;
    if (force && !reason.trim()) { setInvalid(true); return; }
    const body = { force_override_reviewed: force, reason: reason.trim() || undefined };
    await run(async () => {
      if (batchMode) {
        const result = await assessmentsApi.createRejudgeBatch({ assessment_id: assessment.id, ...body });
        setBatch(result.batch);
      } else await assessmentsApi.rejudgeSubmission(target, body);
    }, t(batchMode ? 'assessments.batchRejudgeCreated' : 'assessments.singleRejudgeCreated'), done);
  }
  async function more() {
    if (!after || loading) return;
    setLoading(true);
    setLoadError(false);
    try {
      const page = await assessmentsApi.listSubmissions(assessment.id, after);
      setAfter(page.next_cursor);
      setExtra(rows => rows.concat(page.submissions ?? []));
    } catch (err) {
      if (err instanceof ApiError && [403, 404].includes(err.status)) props.onRevoked();
      else setLoadError(true);
    } finally { setLoading(false); }
  }
  const rows = extra.length ? submissions.concat(extra) : submissions;
  return <>
    <section className="card">
      <div className="card-head subjective-row">
        <strong>{t('assessments.gradebookTitle')}</strong>
        <button type="button" className="btn btn-sm" onClick={() => setRebuild(true)}>{t('assessments.rebuildGradebook')}</button>
      </div>
      {!scores.length ? <div className="card-pad">{t('assessments.gradebookEmpty')}</div> : <table className="tbl">
        <thead><tr><th>{t('assessments.colUser')}</th><th>{t('assessments.colItem')}</th>
          <th>{t('assessments.colEffectivePoints')}</th><th>{t('submissions.colVerdict')}</th><th>{t('assessments.colSubmissionCount')}</th></tr></thead>
        <tbody>{scores.map(score => <tr key={score.user_id + ':' + score.assessment_item_id}>
          <td className="mono">{score.user_id}</td>
          <td className="mono" title={score.assessment_item_id}>{shortId(score.assessment_item_id)}</td>
          <td className="mono">{score.effective_points?.toFixed(2) ?? '—'}</td>
          <td>{score.effective_verdict ? <span className={verdictBadgeClass(score.effective_verdict)}>
            {t(('verdicts.' + score.effective_verdict) as TranslationKey)}
          </span> : '—'}</td><td className="mono">{score.submission_count}</td>
        </tr>)}</tbody>
      </table>}
    </section>
    <section className="card">
      <div className="card-head subjective-row">
        <strong>{t('assessments.rejudgeSectionTitle')}</strong>
        <button type="button" className="btn btn-sm" onClick={() => setTarget('batch')}>{t('assessments.batchRejudgeSubmit')}</button>
      </div>
      {batch && <div className="card-pad"><code className="mono">{batch.id}</code> · {batch.status} · {t('assessments.batchStatus', {
        queued: batch.enqueued_count, skipped: batch.skipped_count,
      })}</div>}
      {!rows.length ? <div className="card-pad">{t('submissions.empty')}</div> : <table className="tbl">
        <thead><tr><th>{t('submissions.colSubId')}</th><th>{t('assessments.colUser')}</th><th>{t('submissions.colStatus')}</th>
          <th>{t('submissions.colVerdict')}</th><th>{t('submissions.colScore')}</th><th /></tr></thead>
        <tbody>{rows.map(sub => {
          const report = assessmentReportUrl(assessment.id, sub);
          return <ResourceRow key={sub.id} active={!!report}>
            <td className="mono" title={sub.id}>{report ? <Link to={report} data-row-link
              aria-label={t('submissions.viewReport') + ' ' + shortId(sub.id)}>{shortId(sub.id)}</Link> : shortId(sub.id)}</td>
            <td className="mono" title={sub.user_id}>{shortId(sub.user_id)}</td>
            <SubmissionResultCells submission={sub} />
            <td><div className="subjective-row">
              {sub.user_id !== user?.id && sub.active_evaluation_id &&
                (sub.effective_status === 'Completed' || sub.effective_status === 'AwaitingReview') && <Link className="btn btn-sm"
                to={'/review?filter=all&assessmentId=' + assessment.id + '&submissionId=' + sub.id}>
                {t(sub.effective_status === 'Completed' ? 'review.kindOverride' : 'review.kindInitial')}
              </Link>}
              <button type="button" className="btn btn-sm" onClick={() => setTarget(sub.id)}>{t('assessments.singleRejudgeBtn')}</button>
            </div></td>
          </ResourceRow>;
        })}</tbody>
      </table>}
      {loadError ? <PersistentError message={t('common.unknownError')} onRetry={more} /> : after &&
        <button type="button" className="btn btn-sm" disabled={loading} onClick={more}>{t('submissions.loadMore')}</button>}
    </section>
    {rebuild && <ConfirmDialog open title={t('assessments.rebuildGradebook')} busy={busy} error={error} onClose={close}
      description={t('assessments.rebuildRisk', { title: assessment.title })} confirmLabel={t('assessments.rebuildGradebook')}
      onConfirm={() => void run(() => assessmentsApi.rebuildGradebook(assessment.id), t('assessments.gradebookRebuilt'), done)} />}
    {target && <Dialog open title={action} onClose={close} busy={busy} dirty={force || !!reason}
      description={batchMode ? t('assessments.batchRisk', { title: assessment.title }) : t('assessments.rejudgeRisk', { id: target })}>
      <label className="subjective-row"><input type="checkbox" checked={force} disabled={busy}
        onChange={e => { setForce(e.target.checked); setInvalid(false); }} />{t('assessments.forceOverrideLabel')}</label>
      {force && <div className="alert alert-warn">{t('assessments.forceOverrideWarning')}</div>}
      <label>{t('assessments.rejudgeReasonPlaceholder')}
        <input className="input" disabled={busy} required={force} value={reason} aria-invalid={invalid}
          aria-describedby={invalid ? 'rejudge-error' : undefined} onChange={e => { setReason(e.target.value); setInvalid(false); }} />
      </label>
      <PersistentError message={invalid ? t('assessments.rejudgeReasonRequired') : error ?? null} id="rejudge-error" />
      <div className="ui-actions">
        <DialogClose type="button" className="btn" disabled={busy}>{t('common.cancel')}</DialogClose>
        <button type="button" className="btn btn-danger" disabled={busy} onClick={rejudge}>{action}</button>
      </div>
    </Dialog>}
  </>;
}
