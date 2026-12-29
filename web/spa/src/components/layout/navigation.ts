import type { AssessmentCollaboration } from '../../api/assessments';
import type { TranslationKey } from '../../i18n';
import type { GlobalRole } from '../../types/api';

export interface NavItemDef {
  collaboration?: keyof AssessmentCollaboration;
  id: string;
  to: string;
  labelKey: TranslationKey;
  roles: readonly GlobalRole[];
}

export interface NavGroupDef {
  id: 'learning' | 'authoring' | 'operations';
  labelKey: TranslationKey;
  roles: readonly GlobalRole[];
  items: readonly NavItemDef[];
}

const ALL_ROLES: readonly GlobalRole[] = ['student', 'instructor', 'admin'];
const STAFF_ROLES: readonly GlobalRole[] = ['instructor', 'admin'];
const ADMIN_ROLES: readonly GlobalRole[] = ['admin'];

export const NAV_GROUPS: readonly NavGroupDef[] = [
  {
    id: 'learning',
    labelKey: 'nav.groups.learning',
    roles: ALL_ROLES,
    items: [
      { id: 'home', to: '/', labelKey: 'home.title', roles: ALL_ROLES },
      { id: 'problems', to: '/problems', labelKey: 'nav.items.problems', roles: ALL_ROLES },
      { id: 'assessments', to: '/assessments', labelKey: 'nav.items.assessments', roles: ALL_ROLES },
      { id: 'submissions', to: '/submissions', labelKey: 'nav.items.submissions', roles: ALL_ROLES },
    ],
  },
  {
    id: 'authoring',
    labelKey: 'nav.groups.authoring',
    roles: ALL_ROLES,
    items: [
      {
        id: 'authoringProblems',
        to: '/authoring/problems',
        labelKey: 'nav.items.authoringProblems',
        roles: STAFF_ROLES,
      },
      {
        id: 'authoringAssessments',
        to: '/authoring/assessments',
        labelKey: 'nav.items.authoringAssessments',
        roles: STAFF_ROLES,
        collaboration: 'manage',
      },
      { id: 'review', to: '/review', labelKey: 'nav.items.review', roles: ADMIN_ROLES, collaboration: 'review' },
    ],
  },
  {
    id: 'operations',
    labelKey: 'nav.groups.operations',
    roles: ADMIN_ROLES,
    items: [
      { id: 'adminOps', to: '/admin/ops', labelKey: 'nav.items.adminOps', roles: ADMIN_ROLES },
      { id: 'adminNodes', to: '/admin/nodes', labelKey: 'nav.items.adminNodes', roles: ADMIN_ROLES },
      { id: 'adminUsers', to: '/admin/users', labelKey: 'nav.items.adminUsers', roles: ADMIN_ROLES },
      { id: 'adminAudit', to: '/admin/audit', labelKey: 'nav.items.adminAudit', roles: ADMIN_ROLES },
      {
        id: 'adminDiagnostics',
        to: '/admin/diagnostics',
        labelKey: 'nav.items.adminDiagnostics',
        roles: ADMIN_ROLES,
      },
    ],
  },
];

export function getNavGroupsForRole(role: GlobalRole, collaboration?: AssessmentCollaboration): NavGroupDef[] {
  return NAV_GROUPS.filter((group) => group.roles.includes(role)).map((group) => ({
    ...group,
    items: group.items.filter((item) => item.roles.includes(role) ||
      (item.collaboration && collaboration?.[item.collaboration])),
  })).filter(group => group.items.length > 0);
}

export function resolveBreadcrumb(pathname: string): {
  groupLabelKey: TranslationKey | null;
  itemLabelKey: TranslationKey | null;
  parent?: string;
} {
  if (pathname === '/profile') return { groupLabelKey: null, itemLabelKey: 'nav.items.profile' };
  if (pathname === '/admin/plugins') pathname = '/admin/nodes';
  for (const group of NAV_GROUPS) {
    for (const item of group.items) {
      if (pathname === item.to || pathname.startsWith(`${item.to}/`)) {
        return { groupLabelKey: group.labelKey, itemLabelKey: item.labelKey, parent: item.to };
      }
    }
  }
  return { groupLabelKey: null, itemLabelKey: null };
}
