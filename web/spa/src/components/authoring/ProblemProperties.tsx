import { useState, type ReactNode } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import { DialogClose, Sheet } from '../ui/Dialog';

interface Properties {
  slug: string;
  visibility: 'private' | 'public';
}

export function ProblemProperties({ slug, visibility, onSlugChange, onVisibilityChange, children }: Properties & {
  onSlugChange: (next: string) => void;
  onVisibilityChange: (next: Properties['visibility']) => void;
  children?: () => ReactNode;
}) {
  const { t } = useLocale();
  const [pending, setPending] = useState<Properties>();
  return <>
    <button type="button" className="btn btn-sm" onClick={() => setPending({ slug, visibility })}>
      {t('authoring.properties')}
    </button>
    {pending && <Sheet open title={t('authoring.properties')} onClose={() => setPending(undefined)}
      dirty={pending.slug !== slug || pending.visibility !== visibility}>
      <label>{t('authoring.fieldSlug')}
        <input className="input mono" value={pending.slug} placeholder={t('authoring.fieldSlugPlaceholder')}
          onChange={e => setPending({ ...pending, slug: e.target.value })} />
      </label>
      <label>{t('authoring.fieldVisibility')}
        <select className="input" value={pending.visibility}
          onChange={e => setPending({ ...pending, visibility: e.target.value === 'public' ? 'public' : 'private' })}>
          <option value="private">{t('problems.visibilityPrivate')}</option>
          <option value="public">{t('problems.visibilityPublic')}</option>
        </select>
      </label>
      {children?.()}
      <div className="ui-actions">
        <DialogClose type="button" className="btn">{t('common.cancel')}</DialogClose>
        <button type="button" className="btn btn-primary" onClick={() => {
          onSlugChange(pending.slug);
          onVisibilityChange(pending.visibility);
          setPending(undefined);
        }}>{t('authoring.apply')}</button>
      </div>
    </Sheet>}
  </>;
}
