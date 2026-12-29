import type {
  AuthConfigResponse,
  LoginResponse,
  MeResponse,
  RegisterResponse,
} from '../types/api';
import { ApiError, apiClient, clearCsrfToken, setCsrfToken } from './client';

export async function getAuthConfig(): Promise<AuthConfigResponse> {
  return apiClient.get<AuthConfigResponse>('/api/v1/auth/config', {
    suppressUnauthorizedRedirect: true,
  });
}

export async function getMe(): Promise<MeResponse> {
  const data = await apiClient.get<MeResponse>('/api/v1/auth/me', {
    suppressUnauthorizedRedirect: true,
  });
  if (data.csrf_token) {
    setCsrfToken(data.csrf_token);
  }
  return data;
}

export async function login(username: string, password: string): Promise<LoginResponse> {
  const data = await apiClient.post<LoginResponse>(
    '/api/v1/auth/login',
    { username, password },
    { suppressUnauthorizedRedirect: true },
  );
  if (data.csrf_token) {
    setCsrfToken(data.csrf_token);
  }
  return data;
}

export async function register(input: {
  username: string;
  email: string;
  display_name?: string;
  password: string;
}): Promise<RegisterResponse> {
  return apiClient.post<RegisterResponse>('/api/v1/auth/register', input, {
    suppressUnauthorizedRedirect: true,
  });
}

export async function logout(): Promise<void> {
  try {
    await apiClient.post<{ status: string }>('/api/v1/auth/logout', undefined, {
      suppressUnauthorizedRedirect: true,
    });
  } catch (error) {
    if (!(error instanceof ApiError && error.status === 401)) throw error;
  }
  clearCsrfToken();
}

export async function changePassword(
  currentPassword: string,
  newPassword: string,
): Promise<void> {
  await apiClient.post<{ status: string }>(
    '/api/v1/auth/change-password',
    {
      current_password: currentPassword,
      new_password: newPassword,
    },
    { suppressUnauthorizedRedirect: true },
  );
  clearCsrfToken();
}
