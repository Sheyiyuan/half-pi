export type JSONValue = null | boolean | number | string | JSONValue[] | { [key: string]: JSONValue };
export type Schema<T> = (input: unknown) => input is T;
export type Infer<S> = S extends Schema<infer T> ? T : never;
type Optional<S> = Schema<S | undefined> & { readonly optional: true };
type Fields = Record<string, Schema<unknown>>;
type ObjectType<S extends Fields> = {
  [K in keyof S as S[K] extends Optional<unknown> ? never : K]: Infer<S[K]>;
} & {
  [K in keyof S as S[K] extends Optional<unknown> ? K : never]?: Exclude<Infer<S[K]>, undefined>;
};

export const str: Schema<string> = (v): v is string =>
  typeof v === "string" && !/[\uD800-\uDFFF]/u.test(v);
export const nonempty: Schema<string> = (v): v is string => str(v) && v.trim().length > 0;
export const bool: Schema<boolean> = (v): v is boolean => typeof v === "boolean";
export const finite: Schema<number> = (v): v is number => typeof v === "number" && Number.isFinite(v);
export const integer: Schema<number> = (v): v is number => Number.isSafeInteger(v);
export const uint: Schema<number> = (v): v is number => integer(v) && v >= 0;
export const positive: Schema<number> = (v): v is number => integer(v) && v > 0;
export const timestamp: Schema<string> = (v): v is string =>
  str(v) && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?(?:Z|[+-]\d\d:\d\d)$/.test(v) &&
  Number.isFinite(Date.parse(v)) && v !== "0001-01-01T00:00:00Z";
export const base64: Schema<string> = (v): v is string =>
  typeof v === "string" && v.length <= 87384 && /^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/.test(v);
export const openFeature: Schema<string> = (v): v is string =>
  typeof v === "string" && v.length <= 64 && /^[a-z0-9][a-z0-9_.-]*$/.test(v);
export const openEventType: Schema<string> = (v): v is string =>
  typeof v === "string" && v.length <= 128 && /^[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)+$/.test(v);

export function plain(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null &&
    (Object.getPrototypeOf(v) === Object.prototype || Object.getPrototypeOf(v) === null);
}

export function enumOf<const T extends string[]>(...values: T): Schema<T[number]> {
  const allowed = new Set<string>(values);
  return (v): v is T[number] => typeof v === "string" && allowed.has(v);
}

export function array<T>(schema: Schema<T>): Schema<T[]> {
  return (v): v is T[] => {
    if (!Array.isArray(v)) return false;
    for (const item of v) if (!schema(item)) return false;
    return true;
  };
}

export function record<T>(schema: Schema<T>): Schema<Record<string, T>> {
  return (v): v is Record<string, T> => plain(v) && Object.values(v).every(schema);
}

export function optional<T>(schema: Schema<T>): Optional<T> {
  return Object.assign((v: unknown): v is T | undefined => v === undefined || schema(v), {
    optional: true as const,
  });
}

export function nullable<T>(schema: Schema<T>): Schema<T | null> {
  return (v): v is T | null => v === null || schema(v);
}

export function maybeEmpty<T extends string>(schema: Schema<T>): Schema<T | ""> {
  return (v): v is T | "" => v === "" || schema(v);
}

export function object<const S extends Fields>(fields: S): Schema<ObjectType<S>> {
  const entries = Object.entries(fields);
  return (v): v is ObjectType<S> => plain(v) &&
    Object.keys(v).every(key => Object.hasOwn(fields, key)) &&
    entries.every(([key, schema]) => Object.hasOwn(v, key) ? schema(v[key]) :
      "optional" in schema);
}

export function json(v: unknown, depth = 0): v is JSONValue {
  if (v === null || str(v) || bool(v) || finite(v)) return true;
  if (depth >= 100) return false;
  if (Array.isArray(v)) return v.every(child => json(child, depth + 1));
  return plain(v) && Object.values(v).every(child => json(child, depth + 1));
}

// Count UTF-8 bytes without reading browser globals or altering display text.
export function utf8Bytes(value: string): number {
  let bytes = 0;
  for (const char of value) {
    const point = char.codePointAt(0)!;
    bytes += point <= 0x7f ? 1 : point <= 0x7ff ? 2 : point <= 0xffff ? 3 : 4;
  }
  return bytes;
}

export function sanitizeControlChars(value: string): string {
  return value.replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f]/g, "");
}
