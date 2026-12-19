import { describe, expect, it } from 'bun:test';
import { publicSettingsDefine, publicSettingsOf } from '../../src/ssr/generator/public-settings';

describe('public settings', () => {
  it('reads a map of names to strings, and none when the block is absent', () => {
    expect(publicSettingsOf(undefined)).toEqual({});
    expect(publicSettingsOf({ basePath: '/docs', $flag: 'on' })).toEqual({ basePath: '/docs', $flag: 'on' });
  });

  it('refuses a name process.env cannot read, NODE_ENV and a value that is not a string', () => {
    expect(() => publicSettingsOf(['x'])).toThrow('putnami.react.public must map each public name to a string value');
    expect(() => publicSettingsOf({ 'base-path': '/' })).toThrow('putnami.react.public.base-path: a public name reads');
    expect(() => publicSettingsOf({ NODE_ENV: 'x' })).toThrow('the client build sets NODE_ENV itself');
    expect(() => publicSettingsOf({ port: 3000 })).toThrow('putnami.react.public.port: a public value is a string');
  });

  it('defines each value as the JSON string a process.env read is replaced with', () => {
    expect(publicSettingsDefine({ basePath: '/docs', quote: 'a"b' })).toEqual({
      'process.env.basePath': '"/docs"',
      'process.env.quote': '"a\\"b"',
    });
  });
});
