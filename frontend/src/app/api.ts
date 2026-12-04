import { HttpClient, HttpErrorResponse } from '@angular/common/http';
import { inject, Injectable } from '@angular/core';
import { forkJoin, map } from 'rxjs';

export interface PublicConfig {
  billing_enabled: boolean;
  allow_registration: boolean;
  public_url: string;
}

export interface User {
  email: string;
  is_admin: boolean;
}

interface Plan {
  plan_id: string;
  name: string;
  monthly_bytes: number;
  max_agents: number;
  retention_days: number;
  price_fen: number;
}

interface UsageEntry {
  ledger_id: string;
  task_id: string;
  bytes: number;
  source: string;
  created_at: string;
}

export interface Overview {
  effective_plan: Plan;
  plan_expires_at?: string;
  month: string;
  used_bytes: number;
  tasks_count: number;
  bonus_bytes: number;
  remaining_bytes: number;
  active_agents: number;
  plans: Plan[];
  recent_ledger: UsageEntry[] | null;
}

export interface Agent {
  agent_id: string;
  name: string;
  hostname: string;
  agent_version: string;
  os_arch: string;
  online: boolean;
  last_seen_at?: string;
}

export interface AgentSetup {
  token: string;
  windows_cmd: string;
  linux_yaml: string;
  linux_run_hint: string;
}

export interface ClientToken {
  token_id: string;
  name: string;
  token_prefix: string;
  created_at: string;
  last_used_at?: string;
}

interface Task {
  task_id: string;
  type: string;
  target_agent_id?: string;
  claimed_by?: string;
  status: string;
  error?: string;
  file_size?: number;
  file_id?: string;
  created_at: string;
}

export interface TaskHistory {
  agents: Agent[];
  tasks: Task[];
}

interface Tenant {
  tenant_id: string;
  name: string;
  owner_email: string;
  plan_id: string;
  used_bytes: number;
  bonus_bytes: number;
  active_agents: number;
}

interface RedemptionCode {
  code: string;
  kind: string;
  plan_id?: string;
  duration_days?: number;
  bonus_bytes?: number;
  redeemed_by_tenant?: string;
}

export interface AdminOverview {
  tenants: Tenant[];
  codes: RedemptionCode[];
}

export type AuthMode = 'login' | 'register';

@Injectable({ providedIn: 'root' })
export class ConsoleApi {
  private readonly http = inject(HttpClient);

  config() { return this.http.get<PublicConfig>('/api/config'); }
  session() { return this.http.get<User>('/api/auth/me'); }
  signIn(mode: AuthMode, credentials: { email: string; password: string; workspace_name: string }) {
    return this.http.post<User>(`/api/auth/${mode}`, credentials);
  }
  signOut() { return this.http.post('/api/auth/logout', null); }

  overview() { return this.http.get<Overview>('/api/billing/overview'); }
  redeem(code: string) { return this.http.post<RedemptionCode>('/api/billing/redeem', { code }); }

  agents() {
    return this.http.get<{ agents: Agent[] | null }>('/api/agents').pipe(map(({ agents }) => agents ?? []));
  }
  createAgent(name: string) { return this.http.post<AgentSetup>('/api/agents', { name }); }
  deleteAgent(id: string) { return this.http.delete(`/api/agents/${encodeURIComponent(id)}`); }
  ping(id: string) { return this.http.post('/api/tasks', { type: 'ping', target_agent_id: id }); }

  tokens() {
    return this.http.get<{ tokens: ClientToken[] | null }>('/api/tokens').pipe(map(({ tokens }) => tokens ?? []));
  }
  createToken(name: string) { return this.http.post<{ token: string }>('/api/tokens', { name }); }
  revokeToken(id: string) { return this.http.delete(`/api/tokens/${encodeURIComponent(id)}`); }

  taskHistory() {
    const tasks = this.http.get<{ tasks: Task[] | null }>('/api/tasks').pipe(map((data) => data.tasks ?? []));
    return forkJoin({ agents: this.agents(), tasks });
  }
  collect(id: string, since: string, include: string[]) {
    const params = include.length ? { since, include } : { since };
    return this.http.post('/api/tasks', { type: 'collect_logs', target_agent_id: id, params });
  }

  adminOverview() {
    const tenants = this.http.get<{ tenants: Tenant[] | null }>('/api/admin/tenants').pipe(map((data) => data.tenants ?? []));
    const codes = this.http.get<{ codes: RedemptionCode[] | null }>('/api/admin/codes').pipe(map((data) => data.codes ?? []));
    return forkJoin({ tenants, codes });
  }
  createCodes(request: { kind: string; plan_id: string; duration_days: number; bonus_gb: number; count: number }) {
    return this.http.post('/api/admin/codes', request);
  }
  grant(tenant: string, request: { plan_id: string; duration_days: number; add_bonus_gb: number }) {
    return this.http.post(`/api/admin/tenants/${encodeURIComponent(tenant)}/grant`, request);
  }
}

export function apiError(error: unknown): string {
  if (error instanceof HttpErrorResponse) {
    if (error.status === 0) return '暂时无法连接 LogRelay。';
    if (typeof error.error?.error === 'string') return error.error.error;
    return `HTTP ${error.status}`;
  }
  return error instanceof Error ? error.message : '请求失败。';
}

export function unauthorized(error: unknown): boolean {
  return error instanceof HttpErrorResponse && error.status === 401;
}
