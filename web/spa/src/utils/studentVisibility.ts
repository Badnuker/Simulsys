export interface StudentVisibilityProjection {
  projected: Record<string, unknown>;
  strippedPaths: string[];
}

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return Boolean(v) && typeof v === 'object' && !Array.isArray(v);
}

function resolveRef(
  root: Record<string, unknown>,
  schema: Record<string, unknown>,
  depth: number,
): Record<string, unknown> {
  if (depth > 32) return schema;
  const ref = schema.$ref;
  if (typeof ref !== 'string' || !ref.startsWith('#/')) {
    return schema;
  }
  const parts = ref.slice(2).split('/');
  let cur: unknown = root;
  for (const part of parts) {
    if (!isPlainObject(cur)) return schema;
    cur = cur[part];
  }
  if (!isPlainObject(cur)) return schema;
  const resolved = resolveRef(root, cur, depth + 1);
  // Preserve sibling annotations like x-student-visible on the referencing schema.
  return { ...resolved, ...schema, $ref: undefined };
}

function visibleProperty(schema: Record<string, unknown>, data: Record<string, unknown>, rootData: Record<string, unknown>): boolean {
  if (schema['x-student-visible'] !== true) return false;
  if (!('x-student-visible-when' in schema)) return true;
  const conditions = schema['x-student-visible-when'];
  return isPlainObject(conditions) && Object.keys(conditions).length > 0 &&
    Object.entries(conditions).every(([key, mode]) => {
      let actual = data[key];
      if (key.startsWith('/')) {
        actual = rootData;
        for (const part of key.slice(1).split('/')) {
          if (!isPlainObject(actual)) return false;
          actual = actual[part.replace(/~1/g, '/').replace(/~0/g, '~')];
        }
      }
      if (typeof actual !== 'string') return false;
      return Array.isArray(mode)
        ? mode.every(value => typeof value === 'string') && mode.includes(actual)
        : mode === actual;
    });
}

function collectProperties(
  root: Record<string, unknown>,
  schema: Record<string, unknown>,
  depth: number,
): Record<string, Record<string, unknown>> {
  const out: Record<string, Record<string, unknown>> = {};
  if (isPlainObject(schema.properties)) {
    for (const [k, v] of Object.entries(schema.properties)) {
      if (isPlainObject(v)) out[k] = v;
    }
  }
  for (const branchKey of ['allOf', 'oneOf', 'anyOf']) {
    const branches = schema[branchKey];
    if (Array.isArray(branches)) {
      for (const b of branches) {
        if (isPlainObject(b)) {
          const resolved = resolveRef(root, b, depth + 1);
          Object.assign(out, collectProperties(root, resolved, depth + 1));
        }
      }
    }
  }
  return out;
}

function projectValue(
  root: Record<string, unknown>,
  rootData: Record<string, unknown>,
  schema: Record<string, unknown>,
  data: unknown,
  path: string,
  stripped: Set<string>,
  depth: number,
): { keep: boolean; value: unknown } {
  if (depth > 32) return { keep: false, value: undefined };
  const resolved = resolveRef(root, schema, depth);

  if (Array.isArray(data)) {
    const itemSchema = isPlainObject(resolved.items)
      ? resolveRef(root, resolved.items, depth + 1)
      : undefined;
    if (!itemSchema) {
      return { keep: true, value: data };
    }
    const itemsOut: unknown[] = [];
    for (const elem of data) {
      if (isPlainObject(elem)) {
        itemsOut.push(projectObject(root, rootData, itemSchema, elem, `${path}[]`, stripped, depth + 1));
      } else {
        itemsOut.push(elem);
      }
    }
    return { keep: true, value: itemsOut };
  }

  if (isPlainObject(data)) {
    const props = collectProperties(root, resolved, depth);
    if (Object.keys(props).length === 0 && !isPlainObject(resolved.additionalProperties)) {
      return { keep: true, value: data };
    }
    return {
      keep: true,
      value: projectObject(root, rootData, resolved, data, path, stripped, depth + 1),
    };
  }

  return { keep: true, value: data };
}

function projectObject(
  root: Record<string, unknown>,
  rootData: Record<string, unknown>,
  schema: Record<string, unknown>,
  data: Record<string, unknown>,
  prefix: string,
  stripped: Set<string>,
  depth: number,
): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  const props = collectProperties(root, schema, depth);

  for (const [key, val] of Object.entries(data)) {
    const fieldPath = prefix ? `${prefix}.${key}` : key;
    const rawPropSchema = props[key];
    if (!rawPropSchema) {
      if (isPlainObject(schema.additionalProperties)) {
        const addResolved = resolveRef(root, schema.additionalProperties, depth + 1);
        if (visibleProperty(addResolved, data, rootData)) {
          const res = projectValue(root, rootData, addResolved, val, fieldPath, stripped, depth + 1);
          if (res.keep) out[key] = res.value;
          continue;
        }
      }
      stripped.add(fieldPath);
      continue;
    }

    const resolvedProp = resolveRef(root, rawPropSchema, depth + 1);
    if (!visibleProperty(resolvedProp, data, rootData)) {
      stripped.add(fieldPath);
      continue;
    }

    const res = projectValue(root, rootData, resolvedProp, val, fieldPath, stripped, depth + 1);
    if (res.keep) {
      out[key] = res.value;
    }
  }
  return out;
}

/**
 * Mirrors Panel's strict default-deny `x-student-visible` projection on the client
 * for the Authoring Workbench live student preview, and lists every stripped field path.
 */
export function projectStudentVisible(
  schema: Record<string, unknown> | undefined | null,
  data: Record<string, unknown> | undefined | null,
): StudentVisibilityProjection {
  if (!isPlainObject(data)) {
    return { projected: {}, strippedPaths: [] };
  }
  if (!isPlainObject(schema)) {
    return { projected: {}, strippedPaths: Object.keys(data).sort() };
  }
  const stripped = new Set<string>();
  const resolvedRoot = resolveRef(schema, schema, 0);
  const projected = projectObject(schema, data, resolvedRoot, data, '', stripped, 0);
  return {
    projected,
    strippedPaths: Array.from(stripped).sort(),
  };
}
