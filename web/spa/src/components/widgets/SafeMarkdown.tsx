import { useMemo } from 'react';
import { renderSafeMarkdown } from '../../utils/safeMarkdown';

interface SafeMarkdownProps {
  content: string;
  className?: string;
}

export function SafeMarkdown({ content, className }: SafeMarkdownProps) {
  const html = useMemo(() => renderSafeMarkdown(content), [content]);

  return (
    <div
      className={className ? `md-prose ${className}` : 'md-prose'}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
}
