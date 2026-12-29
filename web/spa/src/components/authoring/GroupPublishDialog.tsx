import { useLocale } from '../../contexts/LocaleContext';
import type { AttachmentLimits } from '../../utils/answerFiles';
import type { SubjectiveIssue } from '../../utils/subjectivePublish';
import { isSubjectivePlugin } from '../../utils/pluginPresentation';
import { PublicRubric } from '../widgets/PublicRubric';
import { AnswerRules, SubjectivePublishSummary } from './SubjectivePublishSummary';
import type { SubjectivePublicConfig } from '../../types/api';
import type { EditableMember, GroupPreview } from './useGroupPreview';

interface Props {
  members: EditableMember[];
  visibility: 'public' | 'private';
  preview: GroupPreview;
  issues: Map<string, SubjectiveIssue[]>;
  platform?: AttachmentLimits | null;
  busy: boolean;
  onCancel: () => void;
  onLocate: (member: EditableMember) => void;
  onPublish: () => void;
}

export function GroupPublishDialog({ members, visibility, preview, issues, platform, busy, onCancel, onLocate, onPublish }: Props) {
  const { t } = useLocale();
  // The trial may be shuffled. Publication always follows the author's order.
  const questions = new Map(preview.questions.map(question => [question.member_id, question]));
  return (
    <div className="group-dialog" onKeyDown={event => { if (!busy && event.key === 'Escape') onCancel(); }}>
      <section className="card card-pad" role="dialog" aria-modal="true" aria-label={t('authoring.publishConfirmTitle')}>
        <strong>{t('authoring.publishConfirmTitle')}</strong>
        <div>{t('authoring.publishConfirmMessage')}</div>
        <div>{t('problemGroup.publishRules')}</div>
        {members.map((member, index) => {
          const question = questions.get(member.localKey)!;
          const inline = member.source_visibility_scope === 'group_private';
          const config: Partial<SubjectivePublicConfig> | undefined = question.public_problem_config;
          const problems = issues.get(member.localKey);
          return (
            <article key={member.localKey}>
              <div className="subjective-row">
                <strong>#{index + 1} {question.title} · {member.points} {t('problems.pointsUnit')}</strong>
                {!inline && <span className="badge">{t('problemGroup.pinnedVersion', { rev: question.child_revision_no })}</span>}
                <button className="btn btn-xs" type="button" disabled={busy} onClick={() => onLocate(member)}>
                  {t('problemGroup.goToMember', { number: index + 1 })}
                </button>
              </div>
              {problems && <SubjectivePublishSummary config={member.source_draft_config!} issues={problems}
                visibility={visibility} platform={platform} />}
              {!inline && isSubjectivePlugin(member.source_plugin_id) && config && <>
                <small>{t('problemGroup.pinnedRules')}</small>
                <ul><AnswerRules config={question.public_problem_config!} platform={platform} /></ul>
                <PublicRubric config={config} />
                {!!config.manual_grading?.rubric?.length && (
                  <div className="alert alert-warn">{t('authoring.subjective.clues')}</div>
                )}
              </>}
            </article>
          );
        })}
        <div className="subjective-row">
          <button className="btn btn-sm" type="button" autoFocus disabled={busy} onClick={onCancel}>{t('authoring.cancel')}</button>
          <button className="btn btn-primary btn-sm" type="button" disabled={busy} onClick={onPublish}>
            {t(busy ? 'authoring.publishing' : 'authoring.publishConfirmBtn')}
          </button>
        </div>
      </section>
    </div>
  );
}
