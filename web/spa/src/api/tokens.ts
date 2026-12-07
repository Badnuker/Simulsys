import type {
  CreateAPITokenRequest,
  CreateAPITokenResponse,
  ListAPITokensResponse,
} from '../types/api';
import { apiClient } from './client';

export async function listTokens(): Promise<ListAPITokensResponse> {
  return apiClient.get<ListAPITokensResponse>('/api/v1/tokens');
}

export async function createToken(input: CreateAPITokenRequest): Promise<CreateAPITokenResponse> {
  return apiClient.post<CreateAPITokenResponse>('/api/v1/tokens', input);
}

export async function revokeToken(tokenId: string): Promise<void> {
  await apiClient.delete<{ status: string }>(`/api/v1/tokens/${encodeURIComponent(tokenId)}`);
}
