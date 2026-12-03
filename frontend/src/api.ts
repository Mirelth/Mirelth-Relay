// Relay 前端后端调用适配层：优先走 Wails 绑定 App.Invoke，无头模式自动回退到 /_relay/invoke。

export interface ExportSaveOptions {
  content?: string
  defaultName?: string
}

async function invoke<T = any>(channel: string, ...args: unknown[]): Promise<T | null> {
  if (channel === 'io:export') {
    const options = args[0] as ExportSaveOptions | undefined
    if (options?.content) download(options)
    return { ok: true, canceled: false } as T
  }
  const app = window.go?.main?.App
  if (app?.Invoke) {
    try {
      const raw: string | null | undefined = await app.Invoke(channel, JSON.stringify(args))
      return raw == null ? null : (JSON.parse(raw) as T)
    } catch (err) {
      console.error('invoke', channel, err)
      return null
    }
  }
  try {
    const res = await fetch('/_relay/invoke', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ channel, args })
    })
    if (!res.ok) return null
    const raw = await res.text()
    return raw ? (JSON.parse(raw) as T) : null
  } catch (err) {
    console.error('web invoke', channel, err)
    return null
  }
}

function download(options: ExportSaveOptions): void {
  const blob = new Blob([options.content || ''], { type: 'text/csv;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = options.defaultName || 'relay-export.csv'
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export const api = {
  scanAgents: () => invoke('agents:scan'),
  getAgentDetail: (id: string) => invoke('agents:detail', id),
  listSkills: (filter?: Record<string, unknown>) => invoke('skills:list', filter),
  listMcp: (agentId?: string) => invoke('mcp:list', agentId),
  checkMcpHealth: (serverId: string) => invoke('mcp:check', serverId),
  checkAllMcp: (agentId?: string) => invoke('mcp:checkAll', agentId),
  listCommits: (filter?: Record<string, unknown>) => invoke('git:commits', filter),
  getCommitDetail: (commitId: string) => invoke('git:commitDetail', commitId),
  tokenStats: (dimension: string, query?: Record<string, unknown>) => invoke('tokens:stats', dimension, query),
  tokenRecords: (query?: Record<string, unknown>) => invoke('tokens:records', query),
  dashboard: () => invoke('dashboard'),
  refresh: (options?: Record<string, unknown>) => invoke('app:refresh', options),
  lastScan: () => invoke('app:lastScan'),
  listModelProfiles: () => invoke('models:list'),
  saveModelProfile: (profile: Record<string, unknown>) => invoke('models:save', profile),
  deleteModelProfile: (id: string) => invoke('models:delete', id),
  listAppliers: () => invoke('models:appliers'),
  applyModelProfile: (profileId: string, agentIds: string[], options?: Record<string, unknown>) =>
    invoke('models:apply', profileId, agentIds, options),
  wireAgentToGateway: (agentId: string, modelOrGroup = '') =>
    invoke('models:wireGateway', agentId, modelOrGroup),
  listAgentBackups: (agentId: string) => invoke('models:backups', agentId),
  restoreAgentBackup: (agentId: string, backupPath = '') =>
    invoke('models:restoreBackup', agentId, backupPath),
  fetchModelCatalog: (baseURL: string, apiKey: string, kind: string) =>
    invoke('models:catalog', baseURL, apiKey, kind),
  listHooks: () => invoke('hooks:list'),
  listHookTargets: () => invoke('hooks:targets'),
  createHook: (input: Record<string, unknown>) => invoke('hooks:create', input),
  deleteHook: (hookId: string) => invoke('hooks:delete', hookId),
  listSkillCopyTargets: () => invoke('skills:copyTargets'),
  copySkill: (skillId: string, agentIds: string[], overwrite?: boolean) =>
    invoke('skills:copy', skillId, agentIds, overwrite),
  checkUpdate: () => invoke('update:check'),
  getPricing: () => invoke('pricing:get'),
  savePricing: (config: Record<string, unknown>) => invoke('pricing:save', config),
  resetPricing: () => invoke('pricing:reset'),
  securityScan: () => invoke('security:scan'),
  pickRepoDir: () => invoke('security:pickRepo'),
  repoSecurityScan: (repoDir: string) => invoke('security:repoScan', repoDir),
  // LLM 聚合网关
  gwGet: () => invoke('gw:get'),
  gwRegenerateKey: () => invoke('gw:regenKey'),
  gwRevealKey: () => invoke('gw:revealKey'),
  exportSave: (options: ExportSaveOptions) => invoke('io:export', options),
  settingGet: (key: string) => invoke<string | null>('settings:get', key),
  settingSet: (key: string, value: unknown) => invoke<boolean>('settings:set', key, value),
  openExternal: (url: string) => invoke('shell:openExternal', url),
  // 团队仓库（配置层）
  teamRepoInit: () => invoke('teamRepo:init'),
  teamRepoStatus: () => invoke('teamRepo:status'),
  teamRepoAddRemote: (url: string) => invoke('teamRepo:addRemote', url),
  teamRepoPush: () => invoke('teamRepo:push'),
  teamRepoPull: () => invoke('teamRepo:pull'),
  teamRepoSkills: () => invoke('teamRepo:skills'),
  teamRepoRules: () => invoke('teamRepo:rules'),
  teamRepoGetSkill: (name: string) => invoke('teamRepo:getSkill', name),
  teamRepoGetRule: (name: string) => invoke('teamRepo:getRule', name),
  teamRepoSaveSkill: (name: string, content: string) => invoke('teamRepo:saveSkill', name, content),
  teamRepoSaveRule: (name: string, content: string) => invoke('teamRepo:saveRule', name, content),
  teamRepoSyncConfig: () => invoke('teamRepo:syncConfig'),
  teamRepoSaveSyncConfig: (config: Record<string, unknown>) => invoke('teamRepo:saveSyncConfig', config),
  // 任务管理（执行层）
  tasksList: () => invoke('tasks:list'),
  tasksGet: (taskId: string) => invoke('tasks:get', taskId),
  tasksCreate: (input: Record<string, unknown>) => invoke('tasks:create', input),
  tasksUpdateStatus: (taskId: string, status: string) => invoke('tasks:updateStatus', taskId, status),
  tasksDecompose: (taskId: string) => invoke('tasks:decompose', taskId),
  tasksAssignSubTask: (taskId: string, subTaskId: string, agentId: string) =>
    invoke('tasks:assignSubTask', taskId, subTaskId, agentId),
  tasksExecuteSubTask: (taskId: string, subTaskId: string) =>
    invoke('tasks:executeSubTask', taskId, subTaskId),
  tasksMonitor: (taskId: string) => invoke('tasks:monitor', taskId),
  tasksCancel: (taskId: string) => invoke('tasks:cancel', taskId),
  tasksReady: () => invoke('tasks:ready'),
  // 任务队列
  queueStatus: () => invoke('queue:status'),
  queueEnqueue: (taskId: string, priority?: number) => invoke('queue:enqueue', taskId, priority),
  queuePause: () => invoke('queue:pause'),
  queueResume: () => invoke('queue:resume'),
  queueClear: () => invoke('queue:clear'),
  queueTaskIds: () => invoke('queue:taskIds'),
  // 约束管理
  constraintsList: () => invoke('constraints:list'),
  constraintsAdd: (constraint: Record<string, unknown>) => invoke('constraints:add', constraint),
  constraintsUpdate: (id: string, updates: Record<string, unknown>) => invoke('constraints:update', id, updates),
  constraintsDelete: (id: string) => invoke('constraints:delete', id),
  constraintsAgent: (agentId: string) => invoke('constraints:agent', agentId),
  constraintsValidate: (agentId: string, context?: Record<string, unknown>) =>
    invoke('constraints:validate', agentId, context),
  constraintsViolations: (limit = 50) => invoke('constraints:violations', limit),
  gwDiscoverAuths: () => invoke('gw:discoverAuths'),
  gwImportAuth: (sourceId: string, group = '') => invoke('gw:importAuth', sourceId, group),
  gwOAuthStart: (spec: Record<string, unknown>) => invoke('gw:oauthStart', spec),
  gwOAuthStatus: (sessionId: string) => invoke('gw:oauthStatus', sessionId),
  gwOAuthComplete: (sessionId: string, codeOrUrl: string) => invoke('gw:oauthComplete', sessionId, codeOrUrl),
  gwOAuthCancel: (sessionId: string) => invoke('gw:oauthCancel', sessionId),
  gwRefreshAuths: () => invoke('gw:refreshAuths'),
  gwProbeAccounts: (accountId = '') => invoke('gw:probeAccounts', accountId),
  libraryGet: () => invoke('library:get'),
  librarySaveMcp: (mcp: Record<string, unknown>) => invoke('library:saveMcp', mcp),
  libraryDeleteMcp: (name: string) => invoke('library:deleteMcp', name),
  librarySyncMcp: (mcp: Record<string, unknown>, agentIds: string[]) => invoke('library:syncMcp', mcp, agentIds),
  libraryWireHub: (agentIds: string[]) => invoke('library:wireHub', agentIds),
  librarySyncInstructions: (agentIds: string[], content: string) =>
    invoke('library:syncInstructions', agentIds, content),
  memoryList: (prefix = '') => invoke('memory:list', prefix),
  memoryDelete: (key: string) => invoke('memory:delete', key),
  // 信任度评分
  trustScores: () => invoke('trust:scores'),
  trustAgent: (agentId: string) => invoke('trust:agent', agentId),
  trustUpdate: (agentId: string, success: boolean, duration: number) =>
    invoke('trust:update', agentId, success, duration),
  trustFrictionStats: (agentId?: string) => invoke('trust:frictionStats', agentId),
  trustRank: (agentIds: string[]) => invoke('trust:rank', agentIds)
}

export type RelayApi = typeof api

export function installApi(): void {
  window.api = api
  window.onScanCompleted = (cb: () => void) => {
    window.runtime?.EventsOn?.('scan:completed', cb)
    return () => {}
  }
  window.onUpdaterOpen = (cb: (info: any) => void) => {
    window.runtime?.EventsOn?.('update:available', cb)
    return () => {}
  }
}
