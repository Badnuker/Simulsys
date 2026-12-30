import { createContext, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import { ProblemImageSource } from '../../contexts/ProblemImages';
import { renderSafeMarkdown, renderStatementMarkdown, type RenderSafeMarkdownOptions } from '../../utils/safeMarkdown';
import { CheckIcon, CopyIcon } from '../icons/Icons';

export const StatementScope = createContext(false);

interface SafeMarkdownProps {
  content: string;
  className?: string;
  answer?: RenderSafeMarkdownOptions['answer'];
  problemImages?: string;
  statement?: boolean;
}

function SampleBlock({ kind, number, text }: { kind: 'input' | 'output'; number: string | number; text: string }) {
  const { t } = useLocale();
  const [result, setResult] = useState<{ text: string; copied: boolean }>();
  const copied = result?.text === text ? result.copied : undefined;
  useEffect(() => {
    if (!result?.copied) return;
    const timer = window.setTimeout(() => setResult(undefined), 1800);
    return () => window.clearTimeout(timer);
  }, [result]);

  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setResult({ text, copied: true });
    } catch {
      setResult({ text, copied: false });
    }
  }

  const label = t(kind === 'input' ? 'authoring.coding.sampleInput' : 'authoring.coding.sampleOutput', { num: number });
  return (
    <div className="statement-sample">
      <div className="statement-sample-head">
        <strong>{label}</strong>
        <button className="btn btn-xs" type="button" onClick={copy}
          aria-label={t(kind === 'input' ? 'authoring.coding.copySampleInput' : 'authoring.coding.copySampleOutput', { num: number })}>
          {copied ? <CheckIcon size={13} /> : <CopyIcon size={13} />}
          <span aria-live="polite">{t(copied ? 'common.copied' : 'common.copy')}</span>
        </button>
      </div>
      <pre aria-label={label} tabIndex={0}>{text}</pre>
      {copied === false && <div role="alert">{t('authoring.coding.copySampleFailed')}</div>}
    </div>
  );
}

export function SafeMarkdown({ content, className, problemImages, answer, statement }: SafeMarkdownProps) {
  const source = useContext(ProblemImageSource);
  const inStatement = useContext(StatementScope);
  const images = problemImages ?? source;
  const samples = (statement ?? inStatement) && !answer;
  const html = useMemo(() => samples ? renderStatementMarkdown(content, images)
    : renderSafeMarkdown(content, { problemImages: images, answer }), [content, images, answer, samples]);
  const element = useRef<HTMLDivElement>(null);
  const local = answer?.local;
  useLayoutEffect(() => {
    if (!local?.size || !element.current) return;
    const urls = new Map<File, string>();
    for (const image of element.current.querySelectorAll<HTMLImageElement>('img[data-trial-image]')) {
      const file = local.get(image.dataset.trialImage!);
      if (!file) continue;
      const url = urls.get(file) ?? URL.createObjectURL(file);
      urls.set(file, url);
      image.alt = file.name;
      image.src = url;
    }
    return () => { for (const url of urls.values()) URL.revokeObjectURL(url); };
  }, [html, local]);

  const classes = className ? `md-prose ${className}` : 'md-prose';
  if (typeof html === 'string') {
    return <div ref={element} className={classes} dangerouslySetInnerHTML={{ __html: html }} />;
  }
  return (
    <div className={classes}>
      {html.map((part, index) => typeof part === 'string'
        ? <div key={index} dangerouslySetInnerHTML={{ __html: part }} />
        : <div className="statement-samples" key={index}>
            <SampleBlock kind="input" number={part.number} text={part.input} />
            <SampleBlock kind="output" number={part.number} text={part.output} />
          </div>)}
    </div>
  );
}
