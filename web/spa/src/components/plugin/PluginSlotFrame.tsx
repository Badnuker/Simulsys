import {
  DEFAULT_HANDSHAKE_TIMEOUT_MS,
  createHostBridge,
  type ClientValidationError,
  type HostBridgeController,
  type PluginSlotMode,
  type PluginSlotType,
  type ReportViewerMode,
} from '@simulsys/plugin-bridge-sdk';
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import type { AttachmentUploadContext } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import { useTheme } from '../../contexts/ThemeContext';
import type { ArtifactRefReport, UISlotSpec } from '../../types/api';
import { createArtifactProxy } from './artifactProxy';
import { resolvePluginThemeTokens } from './tokens';
import { createUploadProxy } from './uploadProxy';

export interface PluginSlotFrameProps {
  slot: PluginSlotType;
  pluginId: string;
  resolvedVersion: string;
  slotSpec: UISlotSpec;
  assetsBaseUrl?: string;
  mode: PluginSlotMode;
  reportMode?: ReportViewerMode;
  payload: unknown;
  /** Recreate the sandbox on explicit resets, not on ordinary context updates. */
  resetKey?: string | number;
  /** Submission ID for host-proxied readArtifact calls (report_viewer). */
  submissionId?: string | null;
  /** Redacted GradeReport.artifacts[] allowlist for host-proxied readArtifact calls. */
  artifacts?: readonly ArtifactRefReport[];
  /** Practice vs assessment-item upload routing context (answer_input). */
  uploadContext?: AttachmentUploadContext;
  /** A host-imposed upload restriction does not make other plugin fields read-only. */
  uploadDisabledReason?: string;
  /** Called when the plugin emits CHANGE. */
  onChange?: (value: unknown, clientErrors?: ClientValidationError[]) => void;
  /** Notifies parent when the slot enters or exits fallback state. */
  onFallbackChange?: (isFallback: boolean) => void;
  /** Deterministic fallback view rendered on timeout/error/user-switch. */
  fallback?: ReactNode;
  /** Handshake timeout override (ms). Default: 5000. */
  handshakeTimeoutMs?: number;
  /** Optional test override for file picker. */
  pickFileFn?: (accept?: string) => Promise<File | null>;
}

type SlotStatus = 'connecting' | 'ready' | 'fallback_user' | 'fallback_error';

function buildPluginAssetUrl(
  pluginId: string,
  resolvedVersion: string,
  entry: string,
  assetsBaseUrl?: string,
): string {
  const cleanEntry = entry.replace(/^\/+/, '');
  if (assetsBaseUrl && assetsBaseUrl.trim()) {
    const base = assetsBaseUrl.replace(/\/+$/, '');
    return `${base}/${cleanEntry}`;
  }
  return `/plugin-assets/${encodeURIComponent(pluginId)}/${encodeURIComponent(resolvedVersion)}/${cleanEntry}`;
}

/**
 * Sandboxed Plugin UI Slot host frame.
 * Strictly renders iframes with `sandbox="allow-scripts"` (opaque origin, NEVER allow-same-origin),
 * establishes isolated point-to-point MessageChannel handshakes, pushes live UPDATE_CONTEXT
 * without reloading, enforces 5s timeout circuit-breaker, and degrades deterministically.
 */
export function PluginSlotFrame({
  slot,
  pluginId,
  resolvedVersion,
  slotSpec,
  assetsBaseUrl,
  mode,
  reportMode,
  payload,
  resetKey = 0,
  submissionId,
  artifacts = [],
  uploadContext,
  uploadDisabledReason,
  onChange,
  onFallbackChange,
  fallback,
  handshakeTimeoutMs = DEFAULT_HANDSHAKE_TIMEOUT_MS,
  pickFileFn,
}: PluginSlotFrameProps) {
  const { theme } = useTheme();
  const { locale, t } = useLocale();

  const [status, setStatus] = useState<SlotStatus>('connecting');
  const [errorMessage, setErrorMessage] = useState<string | null>(null);
  const [heightPx, setHeightPx] = useState<number>(slot === 'report_viewer' ? 180 : 320);

  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const bridgeRef = useRef<HostBridgeController | null>(null);

  const latestModeRef = useRef(mode);
  latestModeRef.current = mode;

  const latestArtifactsRef = useRef(artifacts);
  latestArtifactsRef.current = artifacts;

  const latestUploadContextRef = useRef(uploadContext);
  latestUploadContextRef.current = uploadContext;
  const latestUploadDisabledReasonRef = useRef(uploadDisabledReason);
  latestUploadDisabledReasonRef.current = uploadDisabledReason;

  const latestOnChangeRef = useRef(onChange);
  latestOnChangeRef.current = onChange;

  const latestPayloadRef = useRef(payload);
  latestPayloadRef.current = payload;

  const tokens = useMemo(() => resolvePluginThemeTokens(theme), [theme]);
  const latestThemeRef = useRef(theme);
  latestThemeRef.current = theme;
  const latestTokensRef = useRef(tokens);
  latestTokensRef.current = tokens;
  const latestLocaleRef = useRef(locale);
  latestLocaleRef.current = locale;
  const lastSyncedContextRef = useRef<{
    theme: typeof theme;
    tokens: typeof tokens;
    locale: typeof locale;
    mode: typeof mode;
    payload: unknown;
  } | null>(null);

  const effectiveReportMode: ReportViewerMode | undefined =
    slot === 'report_viewer' ? (reportMode ?? slotSpec.mode ?? 'augment') : undefined;

  const entryUrl = useMemo(
    () => buildPluginAssetUrl(pluginId, resolvedVersion, slotSpec.entry, assetsBaseUrl),
    [pluginId, resolvedVersion, slotSpec.entry, assetsBaseUrl],
  );

  const iframeKey = `${entryUrl}#${resetKey}`;
  const isFallback = status === 'fallback_user' || status === 'fallback_error';

  useEffect(() => {
    onFallbackChange?.(isFallback);
  }, [isFallback, onFallbackChange]);

  // Reset status when the underlying plugin asset URL changes.
  useEffect(() => {
    setStatus('connecting');
    setErrorMessage(null);
  }, [entryUrl]);

  // Disconnect during the same commit that removes the iframe. A queued CHANGE
  // from its port must not reach the new answer before passive effects run.
  useLayoutEffect(() => {
    if (isFallback) return;
    setStatus('connecting');
    return () => {
      bridgeRef.current?.destroy();
      bridgeRef.current = null;
    };
  }, [iframeKey, isFallback]);

  // Push live context updates (theme, tokens, locale, mode, payload) without reloading iframe.
  useEffect(() => {
    const bridge = bridgeRef.current;
    if (!bridge || status !== 'ready') return;
    const prev = lastSyncedContextRef.current;
    if (
      prev &&
      prev.theme === theme &&
      prev.tokens === tokens &&
      prev.locale === locale &&
      prev.mode === mode &&
      prev.payload === payload
    ) {
      return;
    }
    lastSyncedContextRef.current = { theme, tokens, locale, mode, payload };
    bridge.updateContext({
      theme,
      tokens,
      locale,
      mode,
      payload,
    });
  }, [theme, tokens, locale, mode, payload, status]);

  function enterErrorFallback(message: string) {
    bridgeRef.current?.destroy();
    bridgeRef.current = null;
    setErrorMessage(message);
    setStatus('fallback_error');
  }

  function handleIframeLoad() {
    if (isFallback) return;
    const targetWin = iframeRef.current?.contentWindow;
    if (!targetWin) {
      enterErrorFallback(t('pluginSlot.loadError'));
      return;
    }

    bridgeRef.current?.destroy();

    const artifactProxy = createArtifactProxy({
      submissionId,
      getArtifacts: () => latestArtifactsRef.current,
    });

    const uploadProxy = createUploadProxy({
      getMode: () => latestModeRef.current,
      getDisabledReason: () => latestUploadDisabledReasonRef.current,
      getUploadContext: () => latestUploadContextRef.current,
      pickFileFn,
    });

    lastSyncedContextRef.current = {
      theme: latestThemeRef.current,
      tokens: latestTokensRef.current,
      locale: latestLocaleRef.current,
      mode: latestModeRef.current,
      payload: latestPayloadRef.current,
    };

    const bridge = createHostBridge({
      handshakeTimeoutMs,
      init: {
        slot,
        mode: latestModeRef.current,
        ...(effectiveReportMode ? { report_mode: effectiveReportMode } : {}),
        theme: latestThemeRef.current,
        tokens: latestTokensRef.current,
        locale: latestLocaleRef.current,
        payload: latestPayloadRef.current,
      },
      onReady: () => {
        setStatus('ready');
        setErrorMessage(null);
      },
      onTimeout: () => {
        enterErrorFallback(t('pluginSlot.timeoutError'));
      },
      onChange: (value, clientErrors) => {
        latestOnChangeRef.current?.(value, clientErrors);
      },
      onResize: (clampedPx) => {
        setHeightPx(clampedPx);
      },
      onPluginError: (code, message) => {
        enterErrorFallback(
          t('pluginSlot.pluginReportedError', { code, message }),
        );
      },
      onReadArtifact: (req) => artifactProxy.readArtifact(req),
      onPickAndUploadFile: (req) => uploadProxy.pickAndUploadFile(req),
      onUploadBlob: (req) => uploadProxy.uploadBlob(req),
    });

    bridgeRef.current = bridge;
    bridge.attach(targetWin);
  }

  function handleIframeError() {
    enterErrorFallback(t('pluginSlot.loadError'));
  }

  function handleSwitchToBasic() {
    bridgeRef.current?.destroy();
    bridgeRef.current = null;
    setErrorMessage(null);
    setStatus('fallback_user');
  }

  function handleRetryLoad() {
    bridgeRef.current?.destroy();
    bridgeRef.current = null;
    setErrorMessage(null);
    setStatus('connecting');
  }

  const slotTitle =
    slot === 'problem_editor'
      ? t('pluginSlot.slotProblemEditor')
      : slot === 'answer_input'
        ? t('pluginSlot.slotAnswerInput')
        : t('pluginSlot.slotReportViewer');

  const statusBadge =
    status === 'ready'
      ? { cls: 'badge badge-ok', text: t('pluginSlot.statusReady') }
      : status === 'connecting'
        ? { cls: 'badge badge-accent', text: t('pluginSlot.statusConnecting') }
        : status === 'fallback_user'
          ? { cls: 'badge', text: t('pluginSlot.statusFallback') }
          : { cls: 'badge badge-err', text: t('pluginSlot.statusError') };

  if (isFallback) {
    return (
      <div
        data-testid={`plugin-slot-fallback-${slot}`}
        style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}
      >
        <div
          className={status === 'fallback_error' ? 'alert alert-warn' : 'alert'}
          role={status === 'fallback_error' ? 'alert' : 'status'}
          style={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: '10px',
            flexWrap: 'wrap',
          }}
        >
          <div style={{ display: 'flex', flexDirection: 'column', gap: '2px' }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
              <strong>{slotTitle}</strong>
              {slot !== 'answer_input' && <span className="badge mono">{pluginId}@{resolvedVersion}</span>}
              <span className={statusBadge.cls}>{statusBadge.text}</span>
            </div>
            <span style={{ fontSize: '13px' }}>
              {status === 'fallback_error'
                ? errorMessage
                : slot === 'report_viewer'
                  ? t('pluginSlot.reportFallbackCollapsed')
                  : t('pluginSlot.userSwitchedNotice')}
            </span>
          </div>
          <button
            type="button"
            className="btn btn-xs btn-primary"
            data-testid={`plugin-slot-retry-${slot}`}
            onClick={handleRetryLoad}
          >
            {status === 'fallback_error'
              ? t('pluginSlot.retryLoad')
              : t('pluginSlot.restoreCustom')}
          </button>
        </div>

        {fallback}
      </div>
    );
  }

  return (
    <div
      className="card"
      data-testid={`plugin-slot-frame-${slot}`}
      style={{ overflow: 'hidden' }}
    >
      <div
        className="card-head"
        style={{
          padding: '8px 12px',
          background: 'var(--surface-subtle)',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
          <strong style={{ fontSize: '13.5px' }}>{slotTitle}</strong>
          {slot !== 'answer_input' && <span className="badge mono">{pluginId}@{resolvedVersion}</span>}
          <span className={statusBadge.cls} data-testid={`plugin-slot-status-${slot}`}>
            {statusBadge.text}
          </span>
        </div>
        <button
          type="button"
          className="btn btn-xs"
          data-testid={`plugin-slot-switch-basic-${slot}`}
          onClick={handleSwitchToBasic}
        >
          {t('pluginSlot.switchToBasic')}
        </button>
      </div>

      {uploadDisabledReason && (
        <div role="note" style={{ padding: '8px 12px', fontSize: '13px', color: 'var(--text-muted)' }}>
          {uploadDisabledReason}
        </div>
      )}

      <iframe
        key={iframeKey}
        ref={iframeRef}
        title={slot === 'answer_input' ? slotTitle : `${slotTitle} (${pluginId}@${resolvedVersion})`}
        src={entryUrl}
        sandbox="allow-scripts"
        referrerPolicy="no-referrer"
        data-testid={`plugin-slot-iframe-${slot}`}
        onLoad={handleIframeLoad}
        onError={handleIframeError}
        style={{
          display: 'block',
          width: '100%',
          height: `${heightPx}px`,
          border: 0,
          background: 'var(--surface)',
        }}
      />
    </div>
  );
}
