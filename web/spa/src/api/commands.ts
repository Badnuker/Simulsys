import type { AssessmentCollaboration } from './assessments';
import { apiClient } from './client';

interface CommandResource {
  kind: 'problem' | 'edit' | 'assessment';
  id: string;
  title: string;
  slug?: string;
  manage?: boolean;
}

export interface CommandPage {
  user_id: string;
  collaboration: AssessmentCollaboration;
  results: CommandResource[] | null;
}

export function listCommands(query: string, recent: string[], signal: AbortSignal) {
  const params = new URLSearchParams();
  if (query) params.set('q', query);
  else for (const path of recent) params.append('recent', path.slice(path.lastIndexOf('/') + 1));
  return apiClient.get<CommandPage>('/api/v1/commands?' + params, { signal });
}
