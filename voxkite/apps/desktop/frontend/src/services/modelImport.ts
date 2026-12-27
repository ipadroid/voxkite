import { Call } from '@wailsio/runtime'

export type ImportSource = 'inbox' | 'choose' | 'rescan'
export interface ImportItem {
  id: string
  version: string
  token: string
  verification: 'verified' | 'unverified' | 'blocked'
  license: string
  licenseUrl: string
  commercialWarning: boolean
  size: number
  installed: boolean
  allowed: boolean
}

export interface ImportPreview {
  location: string
  inbox: string
  items: ImportItem[]
  canceled?: boolean
}

const service = 'github.com/ipadroid/voxkite/apps/desktop/services.ModelService.'
export const localImport = {
  preview: (origin: ImportSource) => Call.ByName(service + 'PreviewImports', origin) as
    Promise<ImportPreview> & { cancel?: () => void },
  openInbox: () => Call.ByName(service + 'OpenImportInbox'),
  install: (token: string, consent: boolean) => Call.ByName(service + 'ImportModel', token, consent)
}
