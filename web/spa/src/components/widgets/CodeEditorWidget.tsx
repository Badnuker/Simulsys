import { cpp } from '@codemirror/lang-cpp';
import { json } from '@codemirror/lang-json';
import { python } from '@codemirror/lang-python';
import { StreamLanguage } from '@codemirror/language';
import { verilog } from '@codemirror/legacy-modes/mode/verilog';
import { Compartment, EditorState, Transaction, type Extension } from '@codemirror/state';
import { oneDark } from '@codemirror/theme-one-dark';
import { EditorView } from '@codemirror/view';
import { basicSetup } from 'codemirror';
import { useEffect, useId, useRef, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import { useTheme } from '../../contexts/ThemeContext';
import { useSolvePreference } from '../../hooks/useSolvePreference';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';

export interface CodeEditorWidgetProps {
  language: string;
  code: string;
  allowedLanguages: string[];
  onLanguageChange: (language: string) => void;
  onCodeChange: (code: string) => void;
  languageField?: string;
  codeField?: string;
  errors?: SchemaValidationError[];
  readOnly?: boolean;
}

export function resolveCodeMirrorLanguageExtension(language: string): Extension {
  const norm = language.trim().toLowerCase();
  if (norm === 'c' || norm === 'cpp' || norm === 'c++' || norm.startsWith('cpp') || norm === 'gcc' || norm === 'g++') {
    return cpp();
  }
  if (norm === 'python' || norm === 'python3' || norm.startsWith('py')) {
    return python();
  }
  if (norm === 'json') {
    return json();
  }
  if (norm === 'verilog' || norm === 'systemverilog' || norm === 'sv') {
    return StreamLanguage.define(verilog);
  }
  return [];
}

function getFieldError(errors: SchemaValidationError[] | undefined, field: string): string | null {
  if (!errors?.length) return null;
  const found = errors.find((e) => e.field === field || e.path === `/${field}`);
  return found ? found.message : null;
}

export function CodeEditorWidget({
  language,
  code,
  allowedLanguages,
  onLanguageChange,
  onCodeChange,
  languageField = 'language',
  codeField = 'source_code',
  errors,
  readOnly = false,
}: CodeEditorWidgetProps) {
  const { t } = useLocale();
  const { theme } = useTheme();
  const languageId = useId();
  const sourceLabel = useId();
  const [wrap, setWrap] = useSolvePreference('wrapCode');
  const wrapping = wrap === 'true';
  const [wrapCompartment] = useState(() => new Compartment());
  const hostRef = useRef<HTMLDivElement | null>(null);
  const viewRef = useRef<EditorView | null>(null);
  const onCodeChangeRef = useRef(onCodeChange);
  onCodeChangeRef.current = onCodeChange;

  const langCompartmentRef = useRef(new Compartment());
  const themeCompartmentRef = useRef(new Compartment());
  const readOnlyCompartmentRef = useRef(new Compartment());

  const languages =
    allowedLanguages.length > 0 ? allowedLanguages : language ? [language] : ['cpp', 'c', 'python3'];

  // Initialize CodeMirror 6 EditorView once on mount.
  useEffect(() => {
    const parent = hostRef.current;
    if (!parent) {
      return;
    }

    const updateListener = EditorView.updateListener.of((update) => {
      if (update.docChanged && !update.transactions.some((tr) => tr.annotation(Transaction.remote))) {
        onCodeChangeRef.current(update.state.doc.toString());
      }
    });

    const state = EditorState.create({
      doc: code,
      extensions: [
        basicSetup,
        EditorView.contentAttributes.of({ 'aria-labelledby': sourceLabel }),
        wrapCompartment.of(wrapping ? EditorView.lineWrapping : []),
        langCompartmentRef.current.of(resolveCodeMirrorLanguageExtension(language)),
        themeCompartmentRef.current.of(theme === 'dark' ? oneDark : []),
        readOnlyCompartmentRef.current.of([
          EditorState.readOnly.of(readOnly),
          EditorView.editable.of(!readOnly),
        ]),
        updateListener,
      ],
    });

    const view = new EditorView({
      state,
      parent,
    });
    viewRef.current = view;

    return () => {
      view.destroy();
      viewRef.current = null;
    };
    // Mount once; incremental updates flow through Compartment.reconfigure & doc sync below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    viewRef.current?.dispatch({ effects: wrapCompartment.reconfigure(wrapping ? EditorView.lineWrapping : []) });
  }, [wrapCompartment, wrapping]);

  // Reconfigure syntax highlighting when language changes.
  useEffect(() => {
    const view = viewRef.current;
    if (!view) return;
    view.dispatch({
      effects: langCompartmentRef.current.reconfigure(
        resolveCodeMirrorLanguageExtension(language),
      ),
    });
  }, [language]);

  // Reconfigure theme when Light/Dark switches.
  useEffect(() => {
    const view = viewRef.current;
    if (!view) return;
    view.dispatch({
      effects: themeCompartmentRef.current.reconfigure(theme === 'dark' ? oneDark : []),
    });
  }, [theme]);

  // Reconfigure readOnly state dynamically (e.g., assessment deadline expiry).
  useEffect(() => {
    const view = viewRef.current;
    if (!view) return;
    view.dispatch({
      effects: readOnlyCompartmentRef.current.reconfigure([
        EditorState.readOnly.of(readOnly),
        EditorView.editable.of(!readOnly),
      ]),
    });
  }, [readOnly]);

  // Sync external code changes (e.g., switching problems or resetting form).
  useEffect(() => {
    const view = viewRef.current;
    if (!view) return;
    const current = view.state.doc.toString();
    if (current !== code) {
      view.dispatch({
        changes: { from: 0, to: current.length, insert: code },
        // Restoring or clearing a draft must not emit another user edit.
        annotations: [Transaction.remote.of(true), Transaction.addToHistory.of(false)],
      });
    }
  }, [code]);

  const langError = getFieldError(errors, languageField);
  const codeError = getFieldError(errors, codeField);

  return (
    <div
      className="code-editor"
      data-testid="widget-code-editor"
      data-language={language}
      data-readonly={readOnly ? 'true' : 'false'}
      style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}
    >
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '10px',
          flexWrap: 'wrap',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
          <label
            htmlFor={languageId}
            style={{ fontSize: '13.5px', fontWeight: 600, color: 'var(--text-muted)' }}
          >
            {t('widgets.languageLabel')}
          </label>
          <select
            id={languageId}
            data-testid="code-editor-language-select"
            className="input mono"
            style={{ width: 'auto', minWidth: '140px', padding: '5px 10px' }}
            value={language}
            disabled={readOnly}
            onChange={(e) => onLanguageChange(e.target.value)}
          >
            {languages.map((lang) => (
              <option key={lang} value={lang}>
                {lang}
              </option>
            ))}
          </select>
        </div>

        <label className="code-wrap">
          <input type="checkbox" checked={wrapping} onChange={event => setWrap(event.target.checked ? 'true' : null)} />
          {t('solveSplit.wrap')}
        </label>
        <span className="badge mono">
          {t('widgets.codeChars')}: {code.length}
        </span>
      </div>

      {langError && (
        <div style={{ fontSize: '13px', color: 'var(--err)' }} data-testid="code-editor-lang-error">
          {langError}
        </div>
      )}

      <span className="sr-only" id={sourceLabel}>{t('solveSplit.source')}</span>
      <div ref={hostRef} className="cm-host-wrap" data-testid="codemirror-container" />

      {codeError && (
        <div style={{ fontSize: '13px', color: 'var(--err)' }} data-testid="code-editor-code-error">
          {codeError}
        </div>
      )}
    </div>
  );
}
