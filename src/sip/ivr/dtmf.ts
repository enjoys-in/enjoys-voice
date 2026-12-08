import type { CollectDigitsOptions } from './flow-context';

/** The slice of a drachtio-fsmrf Endpoint that digit collection needs. */
export interface DtmfEndpoint {
  execute(app: string, arg: string): Promise<unknown>;
  play(file: string): Promise<unknown>;
  on(event: 'dtmf', fn: (evt: { dtmf: string }) => void): unknown;
  once(event: 'destroy', fn: () => void): unknown;
  removeListener(event: string, fn: (...args: any[]) => void): unknown;
}

/**
 * Play a prompt (barge-in) and collect up to `maxDigits` keys from DTMF events.
 * Ends on the terminator key, max length, the first-digit timeout (counted after
 * the prompt) or the inter-digit timeout. Resolves '' on no input or hangup.
 */
export async function collectDigits(
  endpoint: DtmfEndpoint,
  prompt: string,
  opts: CollectDigitsOptions,
): Promise<string> {
  const label = opts.label ?? 'collect';
  await endpoint.execute('set', 'playback_terminators=0123456789*#');

  return new Promise<string>((resolve) => {
    let digits = '';
    let settled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;

    const finish = () => {
      if (settled) return;
      settled = true;
      if (timer) clearTimeout(timer);
      endpoint.removeListener('dtmf', onDtmf);
      endpoint.removeListener('destroy', finish);
      console.log(`   ⌨️ ${label}: "${digits}"`);
      resolve(digits);
    };
    const arm = (ms: number) => {
      if (timer) clearTimeout(timer);
      timer = setTimeout(finish, ms);
    };
    const onDtmf = (evt: { dtmf: string }) => {
      if (opts.terminator && evt.dtmf === opts.terminator) return finish();
      digits += evt.dtmf;
      if (digits.length >= opts.maxDigits) return finish();
      arm(opts.interDigitMs);
    };

    endpoint.on('dtmf', onDtmf);
    endpoint.once('destroy', finish);
    endpoint.play(prompt)
      .catch((e: any) => console.warn(`   ⚠️ ${label}: prompt playback failed: ${e?.message}`))
      .finally(() => {
        if (!settled && !digits) arm(opts.firstDigitMs);
      });
  });
}
