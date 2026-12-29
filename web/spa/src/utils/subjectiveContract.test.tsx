import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import counts from '../../../../testdata/subjective/answer-count.json';
import answers from '../../../../testdata/subjective/answer-completeness.json';
import attachments from '../../../../testdata/subjective/attachment-policy.json';
import scores from '../../../../testdata/subjective/scoring.json';
import { checkTrialFiles } from '../components/authoring/SubjectiveTrial';
import { ReviewScoreFields } from '../components/widgets/ReviewScoreFields';
import { LocaleProvider } from '../contexts/LocaleContext';
import { translate } from '../i18n';
import type { ManualGrading, SubjectivePublicConfig } from '../types/api';
import { effectiveLimits } from './answerFiles';
import { reviewScore, startReviewScore } from './reviewValidation';
import { checkSubjectiveAnswer } from './subjectiveAnswer';
import { subjectiveIssues } from './subjectivePublish';

// These examples also drive assessment preflight, file policy and review in Go.
describe('subjective answer contract', () => {
  it.each(counts)('word count: $name', ({ text, template, words }) => {
    const result = checkSubjectiveAnswer({ answer_mode: 'online', answer_template_md: template }, text);
    expect(result.words).toBe(words);
    expect(result.state).toBe(words === 0 ? 'pending' : 'completed');
  });

  it.each(answers)('completeness: $name', ({ config, text, attached, inline_images, state }) => {
    const result = checkSubjectiveAnswer(config as SubjectivePublicConfig, text, attached, inline_images);
    expect({ pending: 'blank', partial: 'partial', completed: 'complete' }[result.state]).toBe(state);
  });

  it.each(attachments.limits)('limits: $name', example => {
    const platform = example.platform ?? attachments.platform;
    const config = { ...example.config, answer_mode: 'file' } as const;
    const issues = subjectiveIssues({ ...config, manual_grading: { mode: 'holistic', max_points: 10 } },
      'Report', 'Submit your report.', 'private', platform);
    expect(issues.map(issue => issue.field)).toEqual(example.invalid_field ? [example.invalid_field] : []);
    if (example.effective) expect(effectiveLimits(config, platform)).toEqual(example.effective);
  });

  it.each(attachments.uploads)('upload: $name', example => {
    const files = example.files.map(({ name, size }) => new File([new Uint8Array(size)], name));
    const result = checkTrialFiles({
      config: { ...example.config, answer_mode: 'file' }, platform: attachments.platform, value: { files },
    }, (key, params) => translate('en-US', key, params));
    expect(result.invalid, result.issues.join(', ')).toBe(!example.accepted);
  });
});

it.each(scores)('subjective review: $name', example => {
  const rubric = example.items?.map((max_points, index) => ({ id: `step${index + 1}`, label: `Step ${index + 1}`, max_points }));
  const grading: ManualGrading = rubric ? { mode: 'analytic', rubric } : { mode: 'holistic', max_points: example.maximum };
  const marks = example.scores ?? [example.score];
  let draft = startReviewScore(grading);
  const form = () => <LocaleProvider><ReviewScoreFields grading={grading} points={example.points} kind="initial_review"
    draft={draft} result={reviewScore(grading, 'initial_review', draft)} onChange={next => { draft = next; }} />
  </LocaleProvider>;
  const { rerender } = render(form());
  const fields = screen.getAllByRole('spinbutton');
  marks.forEach((mark, index) => {
    if (mark == null) return;
    fireEvent.change(fields[index], { target: { value: String(mark) } });
    rerender(form());
  });
  const result = reviewScore(grading, 'initial_review', draft);
  if (example.earned == null) {
    expect(result.payload).toBeNull();
    expect(screen.queryByRole('status')).toBeNull();
  } else {
    expect(result.rate).toBeCloseTo(example.rate!, 12);
    if (rubric) expect(result.payload?.normalized_score).toBeCloseTo(example.rate!, 12);
    else expect(result.payload?.score).toBe(example.score);
    const displayed = Math.round(example.earned * 100) / 100;
    expect(screen.getByRole('status')).toHaveTextContent(`${displayed} / ${example.points}`);
  }
});
