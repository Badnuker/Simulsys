export type GlobalRole = 'admin' | 'instructor' | 'student';

export type PATScope =
  | 'problems:read'
  | 'problems:write'
  | 'assessments:read'
  | 'assessments:write'
  | 'submissions:read'
  | 'submissions:write'
  | 'reviews:write'
  | 'admin';

export const ALL_PAT_SCOPES: readonly PATScope[] = [
  'problems:read',
  'problems:write',
  'assessments:read',
  'assessments:write',
  'submissions:read',
  'submissions:write',
  'reviews:write',
  'admin',
] as const;

export interface User {
  id: string;
  username: string;
  email: string;
  display_name: string;
  global_role: GlobalRole;
  is_active: boolean;
}

export interface AuthConfigResponse {
  self_registration_enabled: boolean;
}

export interface LoginResponse {
  user: User;
  csrf_token: string;
  expires_at: string;
}

export interface MeResponse {
  user: User;
  principal_type: string;
  csrf_token?: string;
  scopes?: string[];
}

export interface RegisterResponse {
  user: User;
}

export interface APIToken {
  id: string;
  name: string;
  token_prefix: string;
  scopes: PATScope[];
  expires_at: string;
  last_used_at?: string;
  revoked_at?: string;
  created_at: string;
}

export interface CreateAPITokenRequest {
  name: string;
  scopes: PATScope[];
  expires_in_seconds?: number;
  expires_at?: string;
}

export interface CreateAPITokenResponse {
  token: string;
  api_token: APIToken;
}

export interface ListAPITokensResponse {
  api_tokens: APIToken[];
}

export interface ErrorEnvelope {
  error?: {
    code?: string;
    message?: string;
    details?: unknown;
  };
  request_id?: string;
}
