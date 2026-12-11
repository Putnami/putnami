/**
 * Counts the input checks built from source (`new Function`) while `action`
 * runs: the global Function constructor is wrapped, and each function whose
 * source holds an accepted-input check is counted. Every function is still built.
 */
export async function checksBuiltFromSource(action: () => Promise<unknown>): Promise<number> {
  const original = globalThis.Function;
  let built = 0;
  const count = (args: unknown[]) => {
    if (args.some((arg) => typeof arg === 'string' && arg.includes('acceptedInput'))) built++;
  };
  globalThis.Function = new Proxy(original, {
    construct(target, args) {
      count(args);
      return Reflect.construct(target, args);
    },
    apply(target, self, args) {
      count(args);
      return Reflect.apply(target, self, args);
    },
  });
  try {
    await action();
  } finally {
    globalThis.Function = original;
  }
  return built;
}
