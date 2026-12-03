export const PROTOCOL_VERSION = 1

export type Role = 'host' | 'participant'

export interface Envelope<T = unknown> {
  v: number
  type: string
  id: string
  session?: string
  payload?: T
}

export interface HelloPayload {
  role: Role
  sessionId?: string
  code?: string
  token: string
  label?: string
  client?: string
}

export interface JoinAcceptedPayload {
  sessionId: string
  role: Role
  workerId?: string
  workerCredential?: string
  serverTime: number
}

export interface JoinRejectedPayload { reason: string }

export interface CapabilitiesPayload {
  logicalConcurrency: number
  kernels: string[]
  wasm: boolean
  resourceProfile: ResourceProfile
  maxWorkers: number
}

export interface WorkerRegisterPayload {
  label: string
  credential: string
  instanceId: string
  capabilities: CapabilitiesPayload
}

export interface BenchmarkResultPayload {
  kernel: string
  durationMs: number
  operations: number
  throughput: number
}

export interface HeartbeatPayload {
  timestamp: number
  rttMs: number
  inFlight: number
  completed: number
  queueDepth: number
}

export interface RequestTaskPayload {
  workerId: string
  capacity: number
  completed: number
}

export interface TaskAssignPayload {
  taskId: string
  jobId: string
  leaseId: string
  workloadId: string
  version: string
  kind: string
  attempt: number
  params: unknown
  expiresAt: number
  leaseMs: number
}

export interface TaskResultPayload {
  taskId: string
  jobId: string
  leaseId: string
  data: string
  checksum: string
  computeMs: number
  bytes: number
}

export interface TaskAckPayload {
  taskId: string
  leaseId: string
  accepted: boolean
  reason?: string
}

export interface TaskCancelPayload {
  taskId: string
  leaseId: string
  reason: string
}

export interface ErrorPayload { code: string; message: string }

export type ResourceProfile = 'low' | 'balanced' | 'high' | 'custom'

export const RESOURCE_LIMITS: Record<ResourceProfile, number> = {
  low: 1,
  balanced: 2,
  high: 4,
  custom: 4,
}

export const KERNELS = ['mandelbrot.v1', 'montecarlo.v1', 'image.filter.v1', 'image.filter.v2'] as const
export type Kernel = (typeof KERNELS)[number]

// --- Coordinator state ------------------------------------------------------

export interface SessionInfo {
  id: string
  code: string
  label: string
  createdAt: string
  expiresAt: string
}

export interface WorkerInfo {
  id: string
  label: string
  status: 'CONNECTING' | 'BENCHMARKING' | 'READY' | 'PAUSED' | 'DISCONNECTED'
  capabilities: {
    logicalConcurrency: number
    kernels: string[]
    wasm: boolean
    resourceProfile: ResourceProfile
    maxWorkers: number
  }
  calibrationMs: number
  measuredOpsPerSecond: number
  throughputEwma: number
  rttMs: number
  slotsUsed: number
  completedTasks: number
  workUnits: number
  lastHeartbeat: string
  connectedAt: string
  reconnectCount: number
  activeTasks: number
  freeSlots: number
}

export type JobState =
  | 'SUBMITTED' | 'RUNNING' | 'WAITING_FOR_WORKERS'
  | 'COMPLETED' | 'CANCELLED' | 'FAILED'

export interface JobInfo {
  id: string
  sessionId: string
  workloadId: string
  version: string
  scheduler: string
  mode: 'distributed' | 'single'
  label?: string
  verificationMode: string
  config?: Record<string, unknown>
  state: JobState
  createdAt: string
  startedAt?: string
  completedAt?: string
  totalTasks: number
  configHash: number
  singleWorkerId?: string
  output?: { width?: number; height?: number; data?: string; tilesAccepted?: number }
  summary?: { estimate?: number; samplesProcessed?: number; absoluteError?: number }
}

export type TaskState =
  | 'QUEUED' | 'LEASED' | 'RUNNING' | 'COMPLETED' | 'FAILED' | 'CANCELLED'

export interface TaskView {
  id: string
  jobId: string
  kind: string
  size: number
  state: TaskState
  workerId?: string
  workerLabel?: string
  previousWorkerId?: string
  attempt: number
  computeMs: number
  reassignCount: number
}

export interface ClusterEvent {
  seq: number
  type: string
  sessionId?: string
  jobId?: string
  taskId?: string
  workerId?: string
  timestamp: number
  message: string
  payload?: unknown
}

export interface JobMetrics {
  jobId: string
  sessionId: string
  workloadId: string
  scheduler: string
  mode: string
  verificationMode: string
  startedAt: string
  completedAt?: string
  wallClockMs: number
  computeMsTotal: number
  queueMsTotal: number
  assignmentMsTotal: number
  resultMsTotal: number
  bytesTotal: number
  tasksCompleted: number
  retries: number
  recoveries: number
  reassigned: number
  verificationMs: number
  unitsVerified: number
  mismatches: number
  workerWork: Record<string, number>
  workerTasks: Record<string, number>
}

export interface RuntimeConfig {
  version: string
  protocol: number
  bindAddr: string
  lanURL: string
  networkMode: string
  tls: boolean
  statePersistence: boolean
  authRequired: boolean
}

export interface UploadedImage {
  inputHash: string
  width: number
  height: number
  bytes: number
}

export interface WorkloadDescriptor {
  id: string
  version: string
  description: string
  kernels: string[]
  maxTasks: number
  output: string
  benchmarked: boolean
}

export interface Snapshot {
  serverAt: number
  protocol: number
  session: SessionInfo
  workers: WorkerInfo[]
  jobs: JobInfo[]
  tasks: TaskView[]
  events: ClusterEvent[]
  metrics: JobMetrics[]
  workloads: WorkloadDescriptor[]
  schedulers: string[]
  settings: {
    heartbeatTimeoutMs: number
    leaseTimeoutMs: number
    verificationMode: string
    maxAttempts: number
  }
}

export interface CreatedSession {
  id: string
  code: string
  label: string
  hostToken: string
  participantToken: string
  inviteURL: string
  shortInviteURL?: string
  createdAt: string
  expiresAt: string
}
