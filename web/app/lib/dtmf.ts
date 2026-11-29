/**
 * Dual-tone multi-frequency (DTMF) Web Audio tone generator shared across
 * the keypad dialer and in-call DTMF drawer.
 */
const DTMF_FREQS: Record<string, [number, number]> = {
  "1": [697, 1209], "2": [697, 1336], "3": [697, 1477],
  "4": [770, 1209], "5": [770, 1336], "6": [770, 1477],
  "7": [852, 1209], "8": [852, 1336], "9": [852, 1477],
  "*": [941, 1209], "0": [941, 1336], "#": [941, 1477],
};

export const VALID_DTMF_KEYS = new Set([...Object.keys(DTMF_FREQS), "+"]);

export function playDtmfTone(key: string) {
  const freqs = DTMF_FREQS[key];
  if (!freqs || typeof AudioContext === "undefined") return;
  const ctx = new AudioContext();
  const gain = ctx.createGain();
  gain.gain.value = 0.14;
  gain.connect(ctx.destination);

  for (const freq of freqs) {
    const osc = ctx.createOscillator();
    osc.frequency.value = freq;
    osc.type = "sine";
    osc.connect(gain);
    osc.start();
    osc.stop(ctx.currentTime + 0.17);
  }

  gain.gain.setValueAtTime(0.14, ctx.currentTime + 0.12);
  gain.gain.exponentialRampToValueAtTime(0.001, ctx.currentTime + 0.17);
  setTimeout(() => ctx.close(), 200);
}
