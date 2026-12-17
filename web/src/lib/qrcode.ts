// Pure TypeScript, zero-dependency ISO/IEC 18004 QR Code Byte-Mode Matrix & SVG encoder.
// Supports Versions 1..20 at Error Correction Level L (up to 858 UTF-8 bytes), 100% local.

const ECC_PER_BLOCK = [0, 7, 10, 15, 20, 26, 18, 20, 24, 30, 18, 20, 24, 26, 30, 22, 24, 28, 30, 28, 28];
const NUM_BLOCKS = [0, 1, 1, 1, 1, 1, 2, 2, 2, 2, 4, 4, 4, 4, 4, 6, 6, 6, 6, 7, 8];

function gfMul(a: number, b: number): number {
  let res = 0;
  for (let x = a, y = b, i = 0; i < 8; i++, y >>= 1) {
    if (y & 1) res ^= x;
    x = (x << 1) ^ (x & 0x80 ? 0x11d : 0);
  }
  return res;
}

function rsRemainder(data: Uint8Array, degree: number): Uint8Array {
  let poly = new Uint8Array([1]);
  for (let i = 0, root = 1; i < degree; i++, root = gfMul(root, 2)) {
    const next = new Uint8Array(poly.length + 1);
    for (let j = 0; j < poly.length; j++) {
      next[j] ^= poly[j];
      next[j + 1] ^= gfMul(poly[j], root);
    }
    poly = next;
  }
  const gen = poly.slice(1);
  const rem = new Uint8Array(degree);
  for (const byte of data) {
    const factor = byte ^ rem[0];
    rem.copyWithin(0, 1);
    rem[degree - 1] = 0;
    for (let j = 0; j < degree; j++) rem[j] ^= gfMul(gen[j], factor);
  }
  return rem;
}

function buildTemplate(version: number) {
  const size = 17 + version * 4;
  const modules = Array.from({ length: size }, () => Array<boolean>(size).fill(false));
  const isFunc = Array.from({ length: size }, () => Array<boolean>(size).fill(false));
  const setFunc = (r: number, c: number, dark: boolean): void => {
    if (r >= 0 && r < size && c >= 0 && c < size) {
      modules[r][c] = dark;
      isFunc[r][c] = true;
    }
  };

  for (let i = 0; i < size; i++) {
    setFunc(6, i, i % 2 === 0);
    setFunc(i, 6, i % 2 === 0);
  }
  for (const [fr, fc] of [[0, 0], [0, size - 7], [size - 7, 0]] as const) {
    for (let dr = -1; dr <= 7; dr++) {
      for (let dc = -1; dc <= 7; dc++) {
        const dist = Math.max(Math.abs(dr - 3), Math.abs(dc - 3));
        setFunc(fr + dr, fc + dc, dist !== 2 && dist !== 4);
      }
    }
  }

  if (version >= 2) {
    const count = Math.floor(version / 7) + 2;
    const step = count === 2 ? size - 13 : Math.ceil((size - 13) / ((count - 1) * 2)) * 2;
    const align = [6];
    for (let pos = size - 7; align.length < count; pos -= step) align.splice(1, 0, pos);
    for (let i = 0; i < count; i++) {
      for (let j = 0; j < count; j++) {
        if ((i === 0 && j === 0) || (i === 0 && j === count - 1) || (i === count - 1 && j === 0)) continue;
        for (let dr = -2; dr <= 2; dr++) {
          for (let dc = -2; dc <= 2; dc++) setFunc(align[i] + dr, align[j] + dc, Math.max(Math.abs(dr), Math.abs(dc)) !== 1);
        }
      }
    }
  }

  for (let i = 0; i <= 8; i++) {
    if (i !== 6) { setFunc(8, i, false); setFunc(i, 8, false); }
    if (i < 8) setFunc(8, size - 1 - i, false);
    if (i < 7) setFunc(size - 1 - i, 8, false);
  }
  setFunc(size - 8, 8, true);

  if (version >= 7) {
    let rem = version << 12;
    for (let i = 17; i >= 12; i--) if ((rem >> i) & 1) rem ^= 0x1f25 << (i - 12);
    const vBits = (version << 12) | rem;
    for (let i = 0; i < 18; i++) {
      const bit = ((vBits >> i) & 1) === 1;
      const a = size - 11 + (i % 3);
      const b = Math.floor(i / 3);
      setFunc(a, b, bit);
      setFunc(b, a, bit);
    }
  }

  let freeModules = 0;
  for (let r = 0; r < size; r++) for (let c = 0; c < size; c++) if (!isFunc[r][c]) freeModules++;
  return { size, modules, isFunc, freeModules };
}

function drawFormatInfo(modules: boolean[][], size: number, mask: number): void {
  const data = 0b01000 | mask;
  let rem = data << 10;
  for (let i = 14; i >= 10; i--) if ((rem >> i) & 1) rem ^= 0x537 << (i - 10);
  const bits = ((data << 10) | rem) ^ 0x5412;
  const bit = (i: number): boolean => ((bits >> i) & 1) === 1;
  for (let i = 0; i <= 5; i++) modules[i][8] = bit(i);
  modules[7][8] = bit(6);
  modules[8][8] = bit(7);
  modules[8][7] = bit(8);
  for (let i = 9; i < 15; i++) modules[8][14 - i] = bit(i);
  for (let i = 0; i < 8; i++) modules[8][size - 1 - i] = bit(i);
  for (let i = 8; i < 15; i++) modules[size - 15 + i][8] = bit(i);
  modules[size - 8][8] = true;
}

function maskBit(mask: number, r: number, c: number): boolean {
  if (mask === 0) return (r + c) % 2 === 0;
  if (mask === 1) return r % 2 === 0;
  if (mask === 2) return c % 3 === 0;
  if (mask === 3) return (r + c) % 3 === 0;
  if (mask === 4) return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0;
  if (mask === 5) return ((r * c) % 2) + ((r * c) % 3) === 0;
  if (mask === 6) return (((r * c) % 2) + ((r * c) % 3)) % 2 === 0;
  return (((r + c) % 2) + ((r * c) % 3)) % 2 === 0;
}

function penaltyScore(m: boolean[][], size: number): number {
  let score = 0;
  let dark = 0;
  for (let i = 0; i < size; i++) {
    let runH = 1, runV = 1, bitsH = 0, bitsV = 0;
    for (let j = 0; j < size; j++) {
      if (m[i][j]) dark++;
      if (j > 0) {
        runH = m[i][j] === m[i][j - 1] ? runH + 1 : 1;
        if (runH >= 5) score += runH === 5 ? 3 : 1;
        runV = m[j][i] === m[j - 1][i] ? runV + 1 : 1;
        if (runV >= 5) score += runV === 5 ? 3 : 1;
      }
      bitsH = ((bitsH << 1) & 0x7ff) | (m[i][j] ? 1 : 0);
      bitsV = ((bitsV << 1) & 0x7ff) | (m[j][i] ? 1 : 0);
      if (j >= 10 && (bitsH === 0x5d0 || bitsH === 0x05d)) score += 40;
      if (j >= 10 && (bitsV === 0x5d0 || bitsV === 0x05d)) score += 40;
      if (i < size - 1 && j < size - 1 && m[i][j] === m[i][j + 1] && m[i][j] === m[i + 1][j] && m[i][j] === m[i + 1][j + 1]) {
        score += 3;
      }
    }
  }
  return score + Math.floor(Math.abs(dark * 20 - size * size * 10) / (size * size)) * 10;
}

export function canEncodeQr(text: string): boolean {
  const payload = new TextEncoder().encode(text);
  return payload.length <= (payload.some((byte) => byte >= 0x80) ? 857 : 858);
}

export function encodeQrMatrix(text: string): { version: number; size: number; modules: boolean[][] } {
  const payload = new TextEncoder().encode(text);
  const needsUtf8Eci = payload.some((byte) => byte >= 0x80);
  let version = 0;
  let tpl: ReturnType<typeof buildTemplate> | null = null;
  let totalDataCw = 0;
  for (let v = 1; v <= 20; v++) {
    const candidate = buildTemplate(v);
    const dataCw = Math.floor(candidate.freeModules / 8) - ECC_PER_BLOCK[v] * NUM_BLOCKS[v];
    if ((needsUtf8Eci ? 12 : 0) + 4 + (v <= 9 ? 8 : 16) + payload.length * 8 <= dataCw * 8) {
      version = v;
      tpl = candidate;
      totalDataCw = dataCw;
      break;
    }
  }
  if (!tpl || version === 0) throw new RangeError('链接长度超出二维码本地编码上限，请先生成短链后再扫码。');

  const bits: number[] = [];
  const pushBits = (val: number, len: number): void => {
    for (let i = len - 1; i >= 0; i--) bits.push((val >>> i) & 1);
  };
  if (needsUtf8Eci) {
    pushBits(0b0111, 4); // ECI mode
    pushBits(26, 8); // UTF-8 character set
  }
  pushBits(0b0100, 4);
  pushBits(payload.length, version <= 9 ? 8 : 16);
  for (const byte of payload) pushBits(byte, 8);
  pushBits(0, Math.min(4, totalDataCw * 8 - bits.length));
  while (bits.length & 7) bits.push(0);

  const dataBytes = new Uint8Array(totalDataCw);
  for (let i = 0; i < bits.length >> 3; i++) {
    for (let k = 0; k < 8; k++) dataBytes[i] = (dataBytes[i] << 1) | bits[(i << 3) + k];
  }
  for (let i = bits.length >> 3, p = 0; i < totalDataCw; i++, p ^= 1) dataBytes[i] = p === 0 ? 0xec : 0x11;

  const blocks = NUM_BLOCKS[version], eccLen = ECC_PER_BLOCK[version];
  const shortLen = Math.floor(totalDataCw / blocks), g1 = blocks - (totalDataCw % blocks);
  const dataBlocks: Uint8Array[] = [], eccBlocks: Uint8Array[] = [];
  for (let b = 0, off = 0; b < blocks; b++) {
    const slice = dataBytes.slice(off, (off += b < g1 ? shortLen : shortLen + 1));
    dataBlocks.push(slice);
    eccBlocks.push(rsRemainder(slice, eccLen));
  }
  const stream: number[] = [];
  for (let i = 0; i <= shortLen; i++) for (let b = 0; b < blocks; b++) if (i < dataBlocks[b].length) stream.push(dataBlocks[b][i]);
  for (let i = 0; i < eccLen; i++) for (let b = 0; b < blocks; b++) stream.push(eccBlocks[b][i]);

  const { size, modules: base, isFunc } = tpl;
  let bitIdx = 0;
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    const upward = (((size - 1 - (right < 6 ? right + 1 : right)) >> 1) & 1) === 0;
    for (let step = 0; step < size; step++) {
      const r = upward ? size - 1 - step : step;
      for (const c of [right, right - 1]) {
        if (!isFunc[r][c]) {
          base[r][c] = bitIdx < stream.length * 8 && ((stream[bitIdx >> 3] >>> (7 - (bitIdx & 7))) & 1) === 1;
          bitIdx++;
        }
      }
    }
  }

  let best = base, bestScore = Number.POSITIVE_INFINITY;
  for (let mask = 0; mask < 8; mask++) {
    const cand = base.map((row, r) => row.map((v, c) => (!isFunc[r][c] && maskBit(mask, r, c) ? !v : v)));
    drawFormatInfo(cand, size, mask);
    const sc = penaltyScore(cand, size);
    if (sc < bestScore) { bestScore = sc; best = cand; }
  }
  return { version, size, modules: best };
}

export function renderQrSvg(text: string): string {
  const { size, modules } = encodeQrMatrix(text);
  const margin = 4, view = size + margin * 2;
  let d = '';
  for (let r = 0; r < size; r++) {
    for (let c = 0; c < size; ) {
      if (!modules[r][c]) { c++; continue; }
      let run = 1;
      while (c + run < size && modules[r][c + run]) run++;
      d += `M${c + margin} ${r + margin}h${run}v1h-${run}z`;
      c += run;
    }
  }
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${view} ${view}" role="img" aria-label="订阅导入二维码"><rect width="${view}" height="${view}" rx="2.5" fill="#ffffff"/><path fill="#0a0b0e" shape-rendering="crispEdges" d="${d}"/></svg>`;
}
