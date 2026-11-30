import type { SchemaDefinition } from '@putnami/runtime';
import { type StandardOutcome, type StandardSchemaV1, validateStandard } from '@putnami/utils';
import type { HttpRequestContext } from '../../http/http-context.type';
import type { HttpResponse } from '../../http/http-response';
import type { RouteHandler, RouteHandlerResult } from '../../http/route.type';
import { useLogger } from '@putnami/runtime';
import { assertCookieAttributes, serializeBoundedCookie } from '../../session/cookie-serialize';
import { signCookieValue, verifyCookieValue } from '../../session/cookie-signing';
import { validateSchema, validationFailure } from './validate';

/** Attributes of a cookie a handler writes with `ctx.setCookie`. */
export interface CookieOptions {
  /** Lifetime in seconds; omitted, the cookie lasts for the browser session. */
  readonly maxAge?: number;
  /** Defaults to `/`. */
  readonly path?: string;
  /** Omitted, the cookie goes back to the host that set it only. */
  readonly domain?: string;
  /** Defaults to whether the request came over HTTPS. */
  readonly secure?: boolean;
  /** Defaults to `true`: page scripts cannot read the cookie. */
  readonly httpOnly?: boolean;
  /** Defaults to `lax`. */
  readonly sameSite?: 'lax' | 'strict' | 'none';
  readonly priority?: 'low' | 'medium' | 'high';
}

/** Where `ctx.clearCookie` finds the cookie it clears: the path and domain it was written with. */
export type ClearCookieOptions = Pick<CookieOptions, 'path' | 'domain'>;

/** The cookies an endpoint declares: one schema, native or Standard, and the names it signs. */
export interface CookieDeclaration {
  readonly schema?: SchemaDefinition;
  readonly standard?: StandardSchemaV1;
  readonly signed: ReadonlySet<string>;
}

const COOKIE_OPTIONS: { coerce: boolean; label: string } = Object.freeze({ coerce: true, label: 'cookies' });

/** RFC 6265 cookie-name: an RFC 9110 token. */
const COOKIE_NAME = /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/;

/** Refuses a cookie name a browser would not send back, so the mistake stops at declaration. */
export function assertCookieName(name: string): void {
  if (!COOKIE_NAME.test(name)) {
    throw new Error(`endpoint.cookies: ${JSON.stringify(name)} is not a valid cookie name (an RFC 9110 token)`);
  }
}

type CookieContext = HttpRequestContext & {
  cookieParams?: () => unknown;
  setCookie?: (name: string, value: unknown, options?: CookieOptions) => void;
  clearCookie?: (name: string, options?: ClearCookieOptions) => void;
  __callbacks?: ((r: HttpResponse) => HttpResponse)[];
};

/**
 * Read, verify and validate the cookies an endpoint declares, expose them on
 * `ctx.cookieParams()`, and let the handler write them with `ctx.setCookie`
 * and `ctx.clearCookie`. Only an endpoint that declares cookies is wrapped, so
 * a route that declares none runs none of this.
 *
 * A signed cookie whose signature does not verify reads as absent, so a
 * cookie signed with a retired secret never locks a browser out of the route
 * that would write it again. Verification goes through Web Crypto and costs a
 * promise; an endpoint that signs nothing validates synchronously.
 */
export function validatingCookies(handler: RouteHandler, declared: CookieDeclaration): RouteHandler {
  return function cookieValidation(ctx: HttpRequestContext) {
    try {
      const raw = requestCookies(ctx);
      const writes = new CookieWrites(ctx as CookieContext, declared);
      const signed = declared.signed.size > 0 ? verifySigned(raw, declared.signed) : undefined;
      if (!signed) return answer(ctx, writes, handler, validate(declared, raw));
      return signed.then((verified) => answer(ctx, writes, handler, validate(declared, verified)));
    } catch (error) {
      // A synchronous rejection leaves as a rejected promise, as an async handler's would.
      return Promise.reject(error);
    }
  };
}

function answer(
  ctx: HttpRequestContext,
  writes: CookieWrites,
  handler: RouteHandler,
  validated: unknown | Promise<unknown>,
): ReturnType<RouteHandler> {
  if (validated instanceof Promise) return validated.then((value) => answer(ctx, writes, handler, value));
  (ctx as CookieContext).cookieParams = () => validated;
  const result = handler(ctx);
  // A signature is computed asynchronously: the answer waits for the cookies
  // the handler wrote, so each leaves with the response.
  if (result instanceof Promise) return result.then((value) => writes.settled(value));
  return writes.pending ? writes.settled(result) : result;
}

function requestCookies(ctx: HttpRequestContext): Record<string, string> {
  const header = ctx.headers.get('Cookie');
  // Bun.CookieMap URI-decodes values and returns {} for an empty or malformed header.
  return header ? new Bun.CookieMap(header).toJSON() : {};
}

/** The request cookies with each signed one replaced by its verified value, or dropped. */
async function verifySigned(raw: Record<string, string>, signed: ReadonlySet<string>): Promise<Record<string, string>> {
  const verified = { ...raw };
  const checks: Promise<void>[] = [];
  for (const name of signed) {
    const value = raw[name];
    if (value === undefined) continue;
    checks.push(
      verifyCookieValue(name, value).then((plain) => {
        if (plain !== undefined) {
          verified[name] = plain;
          return;
        }
        delete verified[name];
        // The name only: the value is what an attacker sent, or a session.
        useLogger('putnami:cookies').warn('A signed cookie did not verify and reads as absent', { cookie: name });
      }),
    );
  }
  await Promise.all(checks);
  return verified;
}

function validate(declared: CookieDeclaration, raw: Record<string, string>): unknown | Promise<unknown> {
  if (declared.schema) return validateSchema(declared.schema, raw, COOKIE_OPTIONS);
  const outcome = validateStandard(declared.standard as StandardSchemaV1, raw, 'cookies');
  return outcome instanceof Promise ? outcome.then(accepted) : accepted(outcome);
}

function accepted(outcome: StandardOutcome): unknown {
  if (outcome.errors) throw validationFailure(outcome.errors);
  return outcome.value;
}

/** The Set-Cookie lines a handler writes, appended to its response once each is ready. */
class CookieWrites {
  private readonly lines: (string | undefined)[] = [];
  private signing: Promise<void>[] | undefined;
  private flushing = false;

  constructor(
    private readonly ctx: CookieContext,
    private readonly declared: CookieDeclaration,
  ) {
    ctx.setCookie = (name, value, options) => this.set(name, value, options);
    ctx.clearCookie = (name, options) => this.write(name, '', { ...options, maxAge: 0 }, false);
  }

  get pending(): boolean {
    return this.signing !== undefined;
  }

  /** The handler's result, once every signature it started is computed. */
  settled(result: RouteHandlerResult): RouteHandlerResult | Promise<RouteHandlerResult> {
    const signing = this.signing;
    if (!signing) return result;
    this.signing = undefined;
    return Promise.all(signing).then(() => this.settled(result));
  }

  private set(name: string, value: unknown, options: CookieOptions = {}): void {
    // A cookie is read back as the string it holds: only a scalar round-trips
    // through the schema, so anything else would answer 400 to every later
    // request, before a handler could clear it.
    if (typeof value !== 'string' && typeof value !== 'number' && typeof value !== 'boolean') {
      throw new Error(
        `ctx.setCookie: ${JSON.stringify(name)} takes a string, a number or a boolean; serialize any other value to a string the schema reads back`,
      );
    }
    this.write(name, String(value), options, this.declared.signed.has(name));
  }

  private write(name: string, value: string, options: CookieOptions, signed: boolean): void {
    if (this.declared.schema && !Object.hasOwn(this.declared.schema, name)) {
      throw new Error(`ctx.setCookie: ${JSON.stringify(name)} is not a cookie this endpoint declares`);
    }
    assertCookieName(name);
    const attributes = {
      path: options.path ?? '/',
      domain: options.domain,
      maxAge: options.maxAge,
      secure: options.secure ?? this.ctx.secured(),
      httpOnly: options.httpOnly ?? true,
      sameSite: options.sameSite ?? 'lax',
      priority: options.priority,
    };
    assertCookieAttributes(name, attributes);
    if (!this.flushing) {
      this.flushing = true;
      this.ctx.__callbacks ??= [];
      this.ctx.__callbacks.push((response) => {
        let r = response;
        for (const line of this.lines) if (line !== undefined) r = r.pushHeader('Set-Cookie', line);
        return r;
      });
    }
    if (!signed || value === '') {
      this.lines.push(serializeBoundedCookie(name, value, attributes));
      return;
    }
    const index = this.lines.push(undefined) - 1;
    const signing = signCookieValue(name, value).then((signedValue) => {
      this.lines[index] = serializeBoundedCookie(name, signedValue, attributes);
    });
    // Observed at once: a handler that throws after writing never awaits it,
    // and its rejection must not surface as an unhandled one.
    signing.catch(() => {});
    this.signing ??= [];
    this.signing.push(signing);
  }
}
