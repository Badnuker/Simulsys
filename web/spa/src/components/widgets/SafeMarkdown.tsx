import { useContext, useMemo } from 'react';
import { ProblemImageSource } from '../../contexts/ProblemImages';
import { renderSafeMarkdown } from '../../utils/safeMarkdown';

interface SafeMarkdownProps {
  content: string;
  className?: string;
  problemImages?: string;
}

export function SafeMarkdown({ content, className, problemImages }: SafeMarkdownProps) {
  const source = useContext(ProblemImageSource);
  const images = problemImages ?? source;
  const html = useMemo(() => renderSafeMarkdown(content, { problemImages: images }), [content, images]);

  return (
    <div
      className={className ? `md-prose ${className}` : 'md-prose'}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
}
