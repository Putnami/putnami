import { afterEach, describe, expect, it } from 'bun:test';
import { Application, application, type Module, module, type Plugin } from '../../src/application';

/**
 * doc/plugins.md: a plugin resolves a provider in start() through the
 * application its owner's root is, whether it is used at the root or in a
 * module, and reaches every public provider of the application and its modules.
 */

class IdentityService {
  readonly seeded: string[] = [];
  seed(name: string): void {
    this.seeded.push(name);
  }
}

class DemoSeedPlugin implements Plugin {
  name = 'demo-seed';
  async start(owner: Module): Promise<void> {
    const app = owner.getRoot();
    if (app instanceof Application) {
      app.context.get(IdentityService).seed('johndoe');
    }
  }
}

let app: Application | undefined;

afterEach(async () => {
  await app?.stop();
  app = undefined;
});

describe('a plugin resolves a provider at start', () => {
  it('through the application, when it is used at the root', async () => {
    app = application().provide(IdentityService).use(new DemoSeedPlugin());
    await app.start();
    expect(app.context.get(IdentityService).seeded).toEqual(['johndoe']);
  });

  it('through the application, when it is used in a module that provides the service', async () => {
    app = application().use(module('identity').provide(IdentityService).use(new DemoSeedPlugin()));
    await app.start();
    expect(app.context.get(IdentityService).seeded).toEqual(['johndoe']);
  });
});
