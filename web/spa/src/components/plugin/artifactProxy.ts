import {
  BridgeError,
  type ReadArtifactRequestMessage,
  type ReadArtifactResult,
} from '@simulsys/plugin-bridge-sdk';
import { submissionsApi } from '../../api/submissions';
import type { ArtifactRefReport } from '../../types/api';

/** Maximum single readArtifact chunk size (4 MiB). */
export const MAX_ARTIFACT_CHUNK_BYTES = 4 * 1024 * 1024;
/** Maximum concurrent in-flight readArtifact requests per slot instance. */
export const MAX_CONCURRENT_ARTIFACT_READS = 4;
/** Maximum cumulative bytes transferred per slot instance session (64 MiB). */
export const MAX_SESSION_ARTIFACT_BYTES = 64 * 1024 * 1024;

export interface ArtifactProxyOptions {
  /** Submission ID owning the redacted GradeReport artifacts. */
  submissionId: string | null | undefined;
  /** Redacted GradeReport.artifacts[] allowlist for this slot instance. */
  getArtifacts: () => readonly ArtifactRefReport[];
  /** Optional fetch implementation override for testing. */
  fetchFn?: typeof fetch;
}

export interface ArtifactProxyStats {
  inFlight: number;
  sessionBytesUsed: number;
}

export interface ArtifactProxy {
  readArtifact: (req: ReadArtifactRequestMessage) => Promise<ReadArtifactResult>;
  getStats: () => ArtifactProxyStats;
}

function findAllowedArtifact(
  artifacts: readonly ArtifactRefReport[],
  artifactId: string,
): ArtifactRefReport | undefined {
  return artifacts.find(
    (item) =>
      (item.artifact_id && item.artifact_id === artifactId) ||
      item.name === artifactId ||
      item.sha256 === artifactId,
  );
}

/**
 * Creates a host-side readArtifact proxy enforcing:
 * 1. Strict allowlist resolution against redacted GradeReport.artifacts[]
 * 2. 4 MiB single-chunk cap (rejects omitted length when total size > 4 MiB)
 * 3. Max 4 concurrent requests per slot instance
 * 4. 64 MiB cumulative session byte quota per slot instance
 */
export function createArtifactProxy(options: ArtifactProxyOptions): ArtifactProxy {
  const fetchImpl = options.fetchFn ?? fetch;
  let inFlight = 0;
  let sessionBytesUsed = 0;

  async function readArtifact(req: ReadArtifactRequestMessage): Promise<ReadArtifactResult> {
    const submissionId = options.submissionId?.trim();
    if (!submissionId) {
      throw new BridgeError('NO_SUBMISSION', 'No active submission context for artifact read');
    }

    const artifact = findAllowedArtifact(options.getArtifacts(), req.artifact_id);
    if (!artifact || !artifact.sha256) {
      throw new BridgeError(
        'ARTIFACT_NOT_FOUND',
        `Artifact "${req.artifact_id}" is not present in the redacted grade report`,
      );
    }

    const totalBytes = Math.max(0, Math.floor(artifact.size_bytes));
    const offset = req.offset ?? 0;
    if (!Number.isInteger(offset) || offset < 0) {
      throw new BridgeError('INVALID_RANGE', 'offset must be a non-negative integer');
    }

    if (req.length !== undefined) {
      if (!Number.isInteger(req.length) || req.length <= 0) {
        throw new BridgeError('INVALID_RANGE', 'length must be a positive integer');
      }
      if (req.length > MAX_ARTIFACT_CHUNK_BYTES) {
        throw new BridgeError(
          'CHUNK_TOO_LARGE',
          `Requested chunk (${req.length} bytes) exceeds 4 MiB single-chunk limit`,
        );
      }
    } else if (totalBytes > MAX_ARTIFACT_CHUNK_BYTES) {
      throw new BridgeError(
        'CHUNK_TOO_LARGE',
        `Artifact (${totalBytes} bytes) exceeds 4 MiB; explicit length <= 4 MiB is required`,
      );
    }

    if (inFlight >= MAX_CONCURRENT_ARTIFACT_READS) {
      throw new BridgeError(
        'CONCURRENCY_LIMIT_EXCEEDED',
        `At most ${MAX_CONCURRENT_ARTIFACT_READS} concurrent artifact reads are allowed per slot`,
      );
    }

    if (offset >= totalBytes) {
      return {
        total_bytes: totalBytes,
        offset,
        buffer: new ArrayBuffer(0),
      };
    }

    const expectedBytes = Math.min(
      req.length ?? totalBytes - offset,
      totalBytes - offset,
      MAX_ARTIFACT_CHUNK_BYTES,
    );

    if (sessionBytesUsed + expectedBytes > MAX_SESSION_ARTIFACT_BYTES) {
      throw new BridgeError(
        'SESSION_QUOTA_EXCEEDED',
        `Artifact read would exceed the 64 MiB cumulative session quota`,
      );
    }

    const endByte = offset + expectedBytes - 1;
    const url = submissionsApi.getArtifactDownloadUrl(submissionId, artifact.sha256);

    inFlight += 1;
    try {
      const response = await fetchImpl(url, {
        method: 'GET',
        credentials: 'include',
        headers: {
          Range: `bytes=${offset}-${endByte}`,
        },
      });

      if (!response.ok && response.status !== 206) {
        throw new BridgeError(
          'ARTIFACT_FETCH_FAILED',
          `Failed to fetch artifact range (HTTP ${response.status})`,
        );
      }

      const rawBuffer = await response.arrayBuffer();
      const buffer =
        rawBuffer.byteLength > expectedBytes && response.status === 200
          ? rawBuffer.slice(offset, offset + expectedBytes)
          : rawBuffer;

      if (buffer.byteLength > MAX_ARTIFACT_CHUNK_BYTES) {
        throw new BridgeError(
          'CHUNK_TOO_LARGE',
          `Returned artifact chunk (${buffer.byteLength} bytes) exceeds 4 MiB limit`,
        );
      }
      if (sessionBytesUsed + buffer.byteLength > MAX_SESSION_ARTIFACT_BYTES) {
        throw new BridgeError(
          'SESSION_QUOTA_EXCEEDED',
          `Artifact read exceeded the 64 MiB cumulative session quota`,
        );
      }

      sessionBytesUsed += buffer.byteLength;
      return {
        total_bytes: totalBytes,
        offset,
        buffer,
      };
    } finally {
      inFlight -= 1;
    }
  }

  return {
    readArtifact,
    getStats: () => ({ inFlight, sessionBytesUsed }),
  };
}
