import { createContext } from 'react';
import type { GroupRevisionMemberPublicView } from '../types/api';

// The source is supplied by the host, never by the Markdown document.
export const ProblemImageSource = createContext<string | undefined>(undefined);

export function problemImageSource(id: string, revision?: string) {
  return `/data/v1/problems/${id}${revision ? `/revisions/${revision}` : ''}/images`;
}

export function memberImageSource(member: GroupRevisionMemberPublicView, group?: string) {
  return group ? `${group}?member_id=${encodeURIComponent(member.member_id)}`
    : problemImageSource(member.child_problem_id, member.child_problem_revision_id);
}

export function assessmentImageSource(assessment: string, item: string, member?: string) {
  return `/data/v1/assessments/${assessment}/items/${item}/images${member ? `?member_id=${encodeURIComponent(member)}` : ''}`;
}

export function imageURL(source: string, digest: string) {
  const [path, query] = source.split('?');
  return `${path}/${digest}${query ? `?${query}` : ''}`;
}
