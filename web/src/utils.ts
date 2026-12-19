import type { ClusterSummary, LeanBucket, SpectrumPct } from './api';

export const LEAN_LABELS: Record<LeanBucket, string> = {
  left: 'Left',
  lean_left: 'Lean Left',
  center: 'Center',
  lean_right: 'Lean Right',
  right: 'Right',
  unknown: 'Unrated',
};

export const LEAN_OPTIONS: LeanBucket[] = [
  'left',
  'lean_left',
  'center',
  'lean_right',
  'right',
  'unknown',
];

export const RATED_LEAN_BUCKETS: Exclude<LeanBucket, 'unknown'>[] = [
  'left',
  'lean_left',
  'center',
  'lean_right',
  'right',
];

export function asArray<T>(value: T[] | null | undefined): T[] {
  return Array.isArray(value) ? value : [];
}

export function normalizeLean(raw?: string | null): LeanBucket {
  if (!raw) return 'unknown';
  const normalized = raw.trim().toLowerCase().replace(/[\s-]+/g, '_');
  if (
    normalized === 'left' ||
    normalized === 'lean_left' ||
    normalized === 'center' ||
    normalized === 'lean_right' ||
    normalized === 'right'
  ) {
    return normalized;
  }
  return 'unknown';
}

export function normalizeDomain(domain: string): string {
  return domain.trim().toLowerCase().replace(/^www\./, '');
}

export function safeExternalURL(raw?: string | null): string | null {
  if (!raw) return null;
  try {
    const parsed = new URL(raw);
    if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
      return parsed.toString();
    }
    return null;
  } catch {
    return null;
  }
}

export function parseTimestampMs(value?: number | string | null): number | null {
  if (value === null || value === undefined || value === '') return null;
  if (typeof value === 'number') {
    if (!Number.isFinite(value) || value <= 0) return null;
    return value > 1e12 ? value : value * 1000;
  }
  const numeric = Number(value);
  if (Number.isFinite(numeric) && /^\d+(\.\d+)?$/.test(value.trim())) {
    return numeric > 1e12 ? numeric : numeric * 1000;
  }
  const parsed = Date.parse(value);
  return Number.isNaN(parsed) ? null : parsed;
}

export function formatRelativeTime(value?: number | string | null): string {
  const ms = parseTimestampMs(value);
  if (ms === null) return '—';
  const diffSec = Math.round((ms - Date.now()) / 1000);
  const absSec = Math.abs(diffSec);
  const rtf = new Intl.RelativeTimeFormat(undefined, { numeric: 'auto' });

  if (absSec < 45) return diffSec <= 0 ? 'just now' : 'in a moment';
  if (absSec < 3600) return rtf.format(Math.round(diffSec / 60), 'minute');
  if (absSec < 86400) return rtf.format(Math.round(diffSec / 3600), 'hour');
  if (absSec < 86400 * 30) return rtf.format(Math.round(diffSec / 86400), 'day');
  return new Date(ms).toLocaleDateString();
}

export function formatExactTime(value?: number | string | null): string {
  const ms = parseTimestampMs(value);
  if (ms === null) return '';
  return new Date(ms).toISOString();
}

export function formatTimelineTime(value?: number | string | null): string {
  const ms = parseTimestampMs(value);
  if (ms === null) return '—';
  return new Intl.DateTimeFormat(undefined, {
    month: 'short',
    day: 'numeric',
    hour: 'numeric',
    minute: '2-digit',
  }).format(new Date(ms));
}

export function formatFactuality(value?: number | null): string | null {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return null;
  }
  if (value >= 0 && value <= 1) {
    return `${Math.round(value * 100)}%`;
  }
  return value.toFixed(1);
}

export function getFactualityTier(value?: number | null): 'high' | 'mid' | 'low' | 'none' {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return 'none';
  }
  const normalized = value > 1 ? value / 100 : value;
  if (normalized >= 0.75) return 'high';
  if (normalized >= 0.5) return 'mid';
  return 'low';
}

export function formatCategoryLabel(raw?: string | null): string {
  if (!raw || !raw.trim()) return 'General';
  return raw
    .trim()
    .replace(/[_-]+/g, ' ')
    .replace(/\b\w/g, (ch) => ch.toUpperCase());
}

export function getRatedSourceCount(cluster: ClusterSummary): number {
  return (
    cluster.left_count +
    cluster.lean_left_count +
    cluster.center_count +
    cluster.lean_right_count +
    cluster.right_count
  );
}

export function normalizeSpectrumPct(
  pct?: SpectrumPct | null,
  cluster?: ClusterSummary,
): { left: number; center: number; right: number; hasData: boolean } {
  if (pct) {
    const rawLeft = Number.isFinite(pct.left) ? Math.max(0, pct.left) : 0;
    const rawCenter = Number.isFinite(pct.center) ? Math.max(0, pct.center) : 0;
    const rawRight = Number.isFinite(pct.right) ? Math.max(0, pct.right) : 0;
    const sum = rawLeft + rawCenter + rawRight;
    if (sum > 0) {
      const isFractional = sum <= 1.01 && rawLeft <= 1 && rawCenter <= 1 && rawRight <= 1;
      const scale = isFractional ? 100 : 1;
      const left = Math.round(rawLeft * scale);
      const center = Math.round(rawCenter * scale);
      const right = Math.round(rawRight * scale);
      return { left, center, right, hasData: true };
    }
  }

  if (cluster) {
    const rated = getRatedSourceCount(cluster);
    if (rated > 0) {
      const left = Math.round(((cluster.left_count + cluster.lean_left_count) / rated) * 100);
      const right = Math.round(((cluster.right_count + cluster.lean_right_count) / rated) * 100);
      const center = Math.max(0, 100 - left - right);
      return { left, center, right, hasData: true };
    }
  }

  return { left: 0, center: 0, right: 0, hasData: false };
}

export function hasUserOverride(fieldSources: Record<string, string> | undefined): boolean {
  if (!fieldSources) return false;
  return Object.values(fieldSources).some((src) => src === 'user_override');
}

export function formatError(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err);
}

export function formatHTTPStatusTone(status?: number | null): string {
  if (!status) return '';
  if (status >= 200 && status < 400) return 'ok';
  if (status === 429) return 'warn';
  return 'err';
}

export function formatInterval(value: string | number): string {
  if (typeof value === 'string') return value;
  if (!Number.isFinite(value) || value <= 0) return '—';
  if (value % 3600 === 0) return `${value / 3600}h`;
  if (value % 60 === 0) return `${value / 60}m`;
  return `${value}s`;
}

export function parseArticleCategories(raw?: string): string[] {
  if (!raw) return [];
  try {
    const parsed = JSON.parse(raw) as unknown;
    if (Array.isArray(parsed)) {
      return parsed
        .filter((item): item is string => typeof item === 'string')
        .map((item) => item.trim().toLowerCase());
    }
  } catch {
    return [];
  }
  return [];
}

export function formatPercent(value: number): string {
  return `${Math.round(value * 100)}%`;
}

export function formatBytes(bytes?: number | null): string {
  if (bytes === null || bytes === undefined || !Number.isFinite(bytes) || bytes < 0) {
    return '—';
  }
  if (bytes === 0) return '0 B';
  if (bytes < 1024) return `${Math.round(bytes)} B`;
  const units = ['KB', 'MB', 'GB', 'TB'];
  let value = bytes / 1024;
  let unitIdx = 0;
  while (value >= 1024 && unitIdx < units.length - 1) {
    value /= 1024;
    unitIdx += 1;
  }
  const formatted = value >= 100 ? Math.round(value).toString() : value.toFixed(1);
  return `${formatted} ${units[unitIdx]}`;
}

const ALLOWED_HTML_TAGS = new Set([
  'p',
  'br',
  'hr',
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'blockquote',
  'pre',
  'code',
  'ul',
  'ol',
  'li',
  'strong',
  'b',
  'em',
  'i',
  'u',
  's',
  'sub',
  'sup',
  'a',
  'figure',
  'figcaption',
  'img',
  'table',
  'thead',
  'tbody',
  'tr',
  'th',
  'td',
  'article',
  'section',
  'div',
  'span',
]);

const DROP_HTML_SUBTREE = new Set([
  'script',
  'style',
  'noscript',
  'iframe',
  'object',
  'embed',
  'svg',
  'math',
  'form',
  'input',
  'button',
  'select',
  'textarea',
]);

export function sanitizeReaderHTML(rawHTML: string): string {
  if (!rawHTML || !rawHTML.trim()) return '';
  if (typeof DOMParser === 'undefined') return '';

  const doc = new DOMParser().parseFromString(rawHTML, 'text/html');

  const cleanNode = (node: Node): void => {
    const children = Array.from(node.childNodes);
    for (const child of children) {
      if (child.nodeType === Node.COMMENT_NODE) {
        child.remove();
        continue;
      }
      if (child.nodeType !== Node.ELEMENT_NODE) {
        continue;
      }
      const el = child as Element;
      const tag = el.tagName.toLowerCase();

      if (DROP_HTML_SUBTREE.has(tag)) {
        el.remove();
        continue;
      }

      if (!ALLOWED_HTML_TAGS.has(tag)) {
        cleanNode(el);
        const parent = el.parentNode;
        if (parent) {
          while (el.firstChild) {
            parent.insertBefore(el.firstChild, el);
          }
          el.remove();
        }
        continue;
      }

      const attrs = Array.from(el.attributes);
      for (const attr of attrs) {
        const name = attr.name.toLowerCase();
        if (name.startsWith('on') || name === 'style' || name === 'srcdoc') {
          el.removeAttribute(attr.name);
          continue;
        }
        if (tag === 'a' && name === 'href') {
          const safe = safeExternalURL(attr.value);
          if (safe) {
            el.setAttribute('href', safe);
          } else {
            el.removeAttribute('href');
          }
          continue;
        }
        if (tag === 'img' && (name === 'src' || name === 'alt' || name === 'title')) {
          if (name === 'src') {
            const safe = safeExternalURL(attr.value);
            if (safe) {
              el.setAttribute('src', safe);
            } else {
              el.removeAttribute('src');
            }
          }
          continue;
        }
        if (tag === 'a' && name === 'title') {
          continue;
        }
        el.removeAttribute(attr.name);
      }

      if (tag === 'a' && el.hasAttribute('href')) {
        el.setAttribute('target', '_blank');
        el.setAttribute('rel', 'noopener noreferrer');
      }
      if (tag === 'img') {
        el.setAttribute('loading', 'lazy');
      }

      cleanNode(el);
    }
  };

  cleanNode(doc.body);
  return doc.body.innerHTML.trim();
}
