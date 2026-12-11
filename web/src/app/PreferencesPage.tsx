// Template/Skill management remains a React business editor. The native
// preferences dialog opens these pages without duplicating their CRUD logic.
import { useParams, Link } from 'react-router-dom'
import { useTranslation } from '@/i18n/react'
import { TemplatesSettings } from './TemplatesSettings'
import { SkillsSettings } from './SkillsSettings'
import { NotFoundPage } from './NotFoundPage'

export default function PreferencesPage() {
  const { section } = useParams()
  const { t } = useTranslation()
  if (section !== 'templates' && section !== 'skills') return <NotFoundPage />
  return <div className="mx-auto w-full max-w-3xl space-y-5 p-6">
    <div className="flex items-center justify-between">
      <h1 className="text-display font-semibold">{t(section === 'templates' ? 'preferences.templates' : 'preferences.skills')}</h1>
      <Link className="text-muted-foreground underline" to="/">{t('nav.boards')}</Link>
    </div>
    {section === 'templates' ? <TemplatesSettings /> : <SkillsSettings />}
  </div>
}
