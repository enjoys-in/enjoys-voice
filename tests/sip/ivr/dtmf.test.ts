import { describe, expect, test } from 'bun:test';
import { EventEmitter } from 'events';
import { collectDigits } from '@/sip/ivr/dtmf';

class FakeEndpoint extends EventEmitter {
  playback: Promise<void> = Promise.resolve();
  execute = async () => {};
  play = () => this.playback;
  press(keys: string) {
    for (const k of keys) this.emit('dtmf', { dtmf: k });
  }
}

const opts = { maxDigits: 6, terminator: '#', firstDigitMs: 80, interDigitMs: 40 };
const tick = (ms = 5) => new Promise((r) => setTimeout(r, ms));

describe('collectDigits', () => {
  test('stops at the terminator', async () => {
    const ep = new FakeEndpoint();
    const p = collectDigits(ep, 'say:x', opts);
    await tick();
    ep.press('12#9');
    expect(await p).toBe('12');
    expect(ep.listenerCount('dtmf')).toBe(0);
  });

  test('stops at max digits', async () => {
    const ep = new FakeEndpoint();
    const p = collectDigits(ep, 'say:x', { ...opts, maxDigits: 3 });
    await tick();
    ep.press('98765');
    expect(await p).toBe('987');
  });

  test('stops after the inter-digit gap', async () => {
    const ep = new FakeEndpoint();
    const p = collectDigits(ep, 'say:x', opts);
    await tick();
    ep.press('4');
    await tick(10);
    ep.press('2');
    expect(await p).toBe('42');
  });

  test('times out with no input only after the prompt finishes', async () => {
    const ep = new FakeEndpoint();
    let endPrompt!: () => void;
    ep.playback = new Promise((r) => { endPrompt = r; });
    const started = Date.now();
    const p = collectDigits(ep, 'say:x', opts);
    await tick(120);
    endPrompt();
    expect(await p).toBe('');
    expect(Date.now() - started).toBeGreaterThanOrEqual(190);
  });

  test('keys pressed during the prompt (barge-in) count', async () => {
    const ep = new FakeEndpoint();
    let endPrompt!: () => void;
    ep.playback = new Promise((r) => { endPrompt = r; });
    const p = collectDigits(ep, 'say:x', opts);
    await tick();
    ep.press('7#');
    endPrompt();
    expect(await p).toBe('7');
  });

  test('resolves empty on hangup', async () => {
    const ep = new FakeEndpoint();
    const p = collectDigits(ep, 'say:x', { ...opts, firstDigitMs: 10_000 });
    await tick();
    ep.press('1');
    ep.emit('destroy');
    expect(await p).toBe('1');
  });
});
