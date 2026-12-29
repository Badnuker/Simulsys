import { useContext, useMemo } from 'react';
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

  return (
    <div
      className={className ? `md-prose ${className}` : 'md-prose'}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
}
