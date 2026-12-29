import { useContext, useLayoutEffect, useMemo, useRef } from 'react';
import { ProblemImageSource } from '../../contexts/ProblemImages';
import { renderSafeMarkdown, type RenderSafeMarkdownOptions } from '../../utils/safeMarkdown';

interface SafeMarkdownProps {
  content: string;
  className?: string;
  answer?: RenderSafeMarkdownOptions['answer'];
  problemImages?: string;
}

export function SafeMarkdown({ content, className, problemImages, answer }: SafeMarkdownProps) {
  const source = useContext(ProblemImageSource);
  const images = problemImages ?? source;
  const html = useMemo(() => renderSafeMarkdown(content, { problemImages: images, answer }), [content, images, answer]);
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

  return (
    <div ref={element}
      className={className ? `md-prose ${className}` : 'md-prose'}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
}
