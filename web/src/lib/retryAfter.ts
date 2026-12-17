const months = ['jan', 'feb', 'mar', 'apr', 'may', 'jun', 'jul', 'aug', 'sep', 'oct', 'nov', 'dec'];
const weekdays = ['sunday', 'monday', 'tuesday', 'wednesday', 'thursday', 'friday', 'saturday'];

// RFC 9110 HTTP-date. Parse the obsolete forms explicitly so asctime is
// always UTC and RFC 850's two-digit year uses the rolling 50-year rule.
function httpDate(raw: string, now: number): number {
  const imf = /^([a-z]{3}), (\d\d) ([a-z]{3}) (\d{4}) (\d\d):(\d\d):(\d\d) GMT$/iu.exec(raw);
  const old = /^([a-z]{6,9}), (\d\d)-([a-z]{3})-(\d\d) (\d\d):(\d\d):(\d\d) GMT$/iu.exec(raw);
  const asc = /^([a-z]{3}) ([a-z]{3}) ([ \d]\d) (\d\d):(\d\d):(\d\d) (\d{4})$/iu.exec(raw);
  const match = imf ?? old ?? (asc && ['', asc[1], asc[3], asc[2], asc[7], asc[4], asc[5], asc[6]]);
  if (!match) return NaN;
  const [, week, day, month, yearText, hour, minute, second] = match;
  const m = months.indexOf(month.toLowerCase());
  if (m < 0 || +day < 1 || +hour > 23 || +minute > 59 || +second > 59) return NaN;
  let year = +yearText;
  if (old) {
    const cutoff = new Date(now);
    cutoff.setUTCFullYear(cutoff.getUTCFullYear() + 50);
    year += Math.floor(cutoff.getUTCFullYear() / 100) * 100;
    if (Date.UTC(year, m, +day, +hour, +minute, +second) > cutoff.getTime()) year -= 100;
  }
  const date = new Date(Date.UTC(year, m, +day, +hour, +minute, +second));
  if (date.getUTCFullYear() !== year || date.getUTCMonth() !== m || date.getUTCDate() !== +day) return NaN;
  const name = weekdays[date.getUTCDay()];
  if (week.toLowerCase() !== (old ? name : name.slice(0, 3))) return NaN;
  return date.getTime();
}

export function retryMessage(res: Response, reason?: string): string {
  if (res.status !== 429 && res.status !== 503) return '';
  const message = reason ?? (res.status === 429 ? '请求过于频繁。' : '服务繁忙。');
  const raw = res.headers.get('Retry-After')?.trim() ?? '';
  const now = Date.now();
  const seconds = /^\d+$/u.test(raw) ? Number(raw) : (httpDate(raw, now) - now) / 1000;
  if (!Number.isSafeInteger(Math.ceil(seconds)) || seconds <= 0) return message + '请稍后重试。';
  return message + '请等待 ' + Math.ceil(seconds / 60) + ' 分钟后重试。';
}
