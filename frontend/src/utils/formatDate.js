const absolute = new Intl.DateTimeFormat('en-GB', { dateStyle: 'medium', timeStyle: 'short' });
const relative = new Intl.RelativeTimeFormat('en', { numeric: 'auto' });

const STEPS = [
  ['year', 365 * 86400],
  ['month', 30 * 86400],
  ['week', 7 * 86400],
  ['day', 86400],
  ['hour', 3600],
  ['minute', 60],
];

const parse = (value) => {
  const date = new Date(value ?? NaN);
  return Number.isNaN(date.getTime()) ? null : date;
};

export function formatDate(value) {
  const date = parse(value);
  return date ? absolute.format(date) : '–';
}

export function timeAgo(value) {
  const date = parse(value);
  if (!date) return '–';
  const seconds = (date.getTime() - Date.now()) / 1000;
  const step = STEPS.find(([, size]) => Math.abs(seconds) >= size);
  // Up for the future: something that goes in seven days does not say six a second later.
  const round = seconds > 0 ? Math.ceil : Math.trunc;
  return step ? relative.format(round(seconds / step[1]), step[0]) : 'just now';
}
