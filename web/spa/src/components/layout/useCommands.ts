import { useEffect, useMemo, useState } from 'react';
import { listCommands, type CommandPage } from '../../api/commands';
import { useLocale } from '../../contexts/LocaleContext';
import type { TranslationKey } from '../../i18n';
import type { GlobalRole } from '../../types/api';
import { getNavGroupsForRole } from './navigation';
import { readRecent } from './recentCommands';

interface Command {
  group: TranslationKey;
  label: string;
  to: string;
  code?: string;
  detail?: TranslationKey;
}

export function useCommands(userId: string, role: GlobalRole, query: string) {
  const { t } = useLocale();
  const [recent] = useState(() => readRecent(userId));
  const [attempt, retry] = useState(0);
  const [response, setResponse] = useState<{ query: string; page?: CommandPage }>();
  useEffect(() => {
    setResponse(undefined);
    const controller = new AbortController();
    const { signal } = controller;
    const timer = window.setTimeout(() => {
      listCommands(query, recent, signal).then(page => {
        if (!signal.aborted) setResponse({ query, page: page.user_id === userId ? page : undefined });
      }).catch(() => {
        if (!signal.aborted) setResponse({ query });
      });
    }, query ? 140 : 0);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [query, attempt, userId, recent]);

  const current = response?.query === query ? response : undefined;
  const page = current?.page;
  const commands = useMemo(() => commandItems(t, role, query, recent, page), [t, role, query, recent, page]);
  return {
    commands,
    loading: !current,
    error: !!current && !page,
    retry: () => retry(n => n + 1),
  };
}

function commandItems(t: ReturnType<typeof useLocale>['t'], role: GlobalRole, query: string, recent: string[], page?: CommandPage) {
  const commands: Command[] = [];
  for (const resource of page?.results ?? []) {
    const { kind, id, title, slug, manage } = resource;
    const group = query ? 'commands.resources' : 'commands.recent';
    if (kind === 'assessment') {
      commands.push({ group, label: title, to: '/assessments/' + id, detail: 'nav.items.assessments' });
      if (manage) commands.push({ group, label: title, to: '/authoring/assessments/' + id, detail: 'nav.items.authoringAssessments' });
    } else {
      commands.push({
        group, code: slug, label: title || t('commands.untitled'),
        to: (kind === 'edit' ? '/authoring/problems/' : '/problems/') + id,
        detail: kind === 'edit' ? 'nav.items.authoringProblems' : 'nav.items.problems',
      });
    }
  }
  if (!query && commands.length) {
    const resolved = new Map(commands.map(item => [item.to, item]));
    commands.length = 0;
    for (const path of recent) {
      const item = resolved.get(path);
      if (item) commands.push(item);
    }
  }
  const filter = query.toLowerCase();
  function shortcut(key: TranslationKey, to: string, group: TranslationKey = 'commands.actions') {
    const label = t(key);
    if (label.toLowerCase().includes(filter)) commands.push({ group, to, label });
  }
  if (role === 'admin' || role === 'instructor') {
    shortcut('authoring.newProblem', '/authoring/problems?create=1');
    shortcut('assessments.createModalTitle', '/authoring/assessments?create=1');
  }
  shortcut('account.profile', '/profile#profile');
  shortcut('account.security', '/profile#security');
  shortcut('account.tokens', '/profile#tokens');
  shortcut('account.preferences', '/profile#preferences');
  for (const group of getNavGroupsForRole(role, page?.collaboration)) {
    for (const item of group.items) shortcut(item.labelKey, item.to, 'commands.pages');
  }
  return commands;
}
