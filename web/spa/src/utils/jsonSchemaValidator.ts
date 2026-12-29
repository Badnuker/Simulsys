import Ajv2020, { type ErrorObject } from 'ajv/dist/2020';

export interface SchemaValidationError {
  path: string;
  field: string;
  message: string;
  keyword: string;
}

export function createAjv(): Ajv2020 {
  return new Ajv2020({
    allErrors: true,
    strict: false,
    validateFormats: false,
  });
}

function normalizeErrorPath(err: ErrorObject): { path: string; field: string } {
  let pointer = err.instancePath || '';
  if (err.keyword === 'required' && typeof err.params?.missingProperty === 'string') {
    pointer = `${pointer}/${err.params.missingProperty}`;
  } else if (
    err.keyword === 'additionalProperties' &&
    typeof err.params?.additionalProperty === 'string'
  ) {
    pointer = `${pointer}/${err.params.additionalProperty}`;
  }
  const clean = pointer.startsWith('/') ? pointer.slice(1) : pointer;
  const field = clean.replace(/\//g, '.') || 'root';
  return {
    path: pointer || '/',
    field,
  };
}

/**
 * Validates an Answer Payload content object against the plugin's Draft 2020-12
 * `answer_payload_schema` independently on the client before submitting.
 */
export function validateAgainstJsonSchema(
  schema: Record<string, unknown> | undefined | null,
  data: unknown,
): SchemaValidationError[] {
  if (!schema || typeof schema !== 'object' || Object.keys(schema).length === 0) {
    return [];
  }

  try {
    const ajv = createAjv();
    const validate = ajv.compile(schema);
    const ok = validate(data);
    if (ok || !validate.errors) {
      return [];
    }

    const seen = new Set<string>();
    const results: SchemaValidationError[] = [];
    for (const err of validate.errors) {
      const { path, field } = normalizeErrorPath(err);
      const message = err.message || err.keyword || 'invalid value';
      const dedupeKey = `${path}::${err.keyword}::${message}`;
      if (seen.has(dedupeKey)) {
        continue;
      }
      seen.add(dedupeKey);
      results.push({
        path,
        field,
        message,
        keyword: err.keyword,
      });
    }
    return results;
  } catch (err) {
    return [
      {
        path: '/',
        field: 'root',
        message: err instanceof Error ? err.message : 'invalid JSON schema',
        keyword: 'schema',
      },
    ];
  }
}
