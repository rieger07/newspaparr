import { useEffect, useMemo, useState } from 'react';
import {
  createArchive,
  getArticleReader,
  updateArticleState,
} from '../api';
import type {
  ArchiveFormat,
  ArchiveRecord,
  ArticleStateResponse,
  ReaderView,
} from '../api';
import {
  LEAN_LABELS,
  formatError,
  formatExactTime,
  formatFactuality,
  formatRelativeTime,
  getFactualityTier,
  normalizeDomain,
  normalizeLean,
  safeExternalURL,
  sanitizeReaderHTML,
} from '../utils';

export interface ReaderTarget {
  articleId: string;
  headline: string;
  sourceName: string;
  sourceDomain: string;
  lean?: string | null;
  factuality?: number | null;
  canonicalUrl?: string | null;
  publishedAt?: number | string | null;
  isRead?: boolean;
  isStarred?: boolean;
}

interface ReaderModalProps {
  target: ReaderTarget | null;
  onClose: () => void;
  onStateChange: (state: ArticleStateResponse) => void;
  onArchiveCreated: (archive: ArchiveRecord) => void;
}

interface InlineFeedback {
  tone: 'success' | 'error';
  text: string;
}

export default function ReaderModal({
  target,
  onClose,
  onStateChange,
  onArchiveCreated,
}: ReaderModalProps) {
  const [reader, setReader] = useState<ReaderView | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [isRead, setIsRead] = useState(false);
  const [isStarred, setIsStarred] = useState(false);
  const [stateBusy, setStateBusy] = useState(false);
  const [archiveBusy, setArchiveBusy] = useState<ArchiveFormat | null>(null);
  const [feedback, setFeedback] = useState<InlineFeedback | null>(null);
  const [reloadTick, setReloadTick] = useState(0);

  const targetId = target?.articleId ?? null;

  useEffect(() => {
    if (!target) {
      setReader(null);
      setError(null);
      setFeedback(null);
      return;
    }

    setIsRead(Boolean(target.isRead));
    setIsStarred(Boolean(target.isStarred));
    setFeedback(null);
    setError(null);
    setLoading(true);
    setReader(null);

    let cancelled = false;
    getArticleReader(target.articleId)
      .then((data) => {
        if (cancelled) return;
        setReader(data);
        setIsRead(Boolean(data.is_read));
        setIsStarred(Boolean(data.is_starred));
      })
      .catch((err) => {
        if (cancelled) return;
        setError(formatError(err));
      })
      .finally(() => {
        if (!cancelled) {
          setLoading(false);
        }
      });

    return () => {
      cancelled = true;
    };
  }, [targetId, reloadTick]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!target) return;
    const handleKey = (evt: KeyboardEvent) => {
      if (evt.key === 'Escape') {
        onClose();
      }
    };
    window.addEventListener('keydown', handleKey);
    return () => window.removeEventListener('keydown', handleKey);
  }, [target, onClose]);

  const sanitizedHTML = useMemo(() => {
    if (!reader?.clean_html) return '';
    return sanitizeReaderHTML(reader.clean_html);
  }, [reader?.clean_html]);

  const plainParagraphs = useMemo(() => {
    const raw = reader?.plain_text?.trim() ?? '';
    if (!raw) return [];
    return raw
      .split(/\n{2,}/)
      .map((block) => block.trim())
      .filter(Boolean);
  }, [reader?.plain_text]);

  if (!target) return null;

  const lean = normalizeLean(target.lean);
  const factualityLabel = formatFactuality(target.factuality);
  const factualityTier = getFactualityTier(target.factuality);
  const outlet = target.sourceName || normalizeDomain(target.sourceDomain);
  const domain = normalizeDomain(target.sourceDomain);
  const displayTitle = reader?.title || target.headline;
  const displayURL = safeExternalURL(reader?.canonical_url || target.canonicalUrl);
  const displayPublished = reader?.published_at ?? target.publishedAt;

  const handleToggleRead = async () => {
    setStateBusy(true);
    setFeedback(null);
    try {
      const updated = await updateArticleState(target.articleId, { is_read: !isRead });
      setIsRead(updated.is_read);
      setIsStarred(updated.is_starred);
      onStateChange(updated);
      setFeedback({
        tone: 'success',
        text: updated.is_read ? 'Marked as read.' : 'Marked as unread.',
      });
    } catch (err) {
      setFeedback({ tone: 'error', text: `Could not update read state: ${formatError(err)}` });
    } finally {
      setStateBusy(false);
    }
  };

  const handleToggleStar = async () => {
    setStateBusy(true);
    setFeedback(null);
    try {
      const updated = await updateArticleState(target.articleId, { is_starred: !isStarred });
      setIsRead(updated.is_read);
      setIsStarred(updated.is_starred);
      onStateChange(updated);
      setFeedback({
        tone: 'success',
        text: updated.is_starred ? 'Article starred.' : 'Star removed.',
      });
    } catch (err) {
      setFeedback({ tone: 'error', text: `Could not update star state: ${formatError(err)}` });
    } finally {
      setStateBusy(false);
    }
  };

  const handleArchive = async (format: ArchiveFormat) => {
    setArchiveBusy(format);
    setFeedback(null);
    try {
      const record = await createArchive(target.articleId, format);
      onArchiveCreated(record);
      if (record.status === 'failed' && record.error_message) {
        setFeedback({ tone: 'error', text: `Archive failed: ${record.error_message}` });
      } else {
        const formatLabel = format === 'both' ? 'Markdown + PDF' : format.toUpperCase();
        setFeedback({
          tone: 'success',
          text: `Archived ${formatLabel} (${record.status}). View in Archives tab.`,
        });
      }
    } catch (err) {
      setFeedback({ tone: 'error', text: `Archive failed: ${formatError(err)}` });
    } finally {
      setArchiveBusy(null);
    }
  };

  return (
    <div
      className="reader-backdrop"
      role="presentation"
      onClick={(evt) => {
        if (evt.target === evt.currentTarget) {
          onClose();
        }
      }}
    >
      <div
        className="reader-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="reader-modal-title"
      >
        <header className="reader-header">
          <div className="reader-header-top">
            <div className="reader-badges">
              <span className="outlet-name">{outlet}</span>
              {domain && <span className="mono cell-sub">{domain}</span>}
              <span className={`spectrum-badge ${lean}`}>{LEAN_LABELS[lean]}</span>
              {factualityLabel && (
                <span className={`chip factuality factuality-${factualityTier}`}>
                  Factuality {factualityLabel}
                </span>
              )}
              {reader?.used_auth_cookie && (
                <span className="chip ok">Cookie Auth</span>
              )}
              {reader?.auth_expired && (
                <span className="chip err">Session Expired</span>
              )}
              {reader?.fallback_to_rss && (
                <span className="chip warn">RSS Summary</span>
              )}
            </div>
            <button type="button" className="btn btn-ghost btn-sm" onClick={onClose}>
              Close
            </button>
          </div>

          <h2 id="reader-modal-title" className="reader-title">
            {displayTitle}
          </h2>

          <div className="reader-byline-row">
            {reader?.byline && <span>By {reader.byline}</span>}
            {reader?.byline && displayPublished && <span className="meta-sep">•</span>}
            {displayPublished && (
              <time
                dateTime={formatExactTime(displayPublished)}
                title={formatExactTime(displayPublished)}
              >
                {formatRelativeTime(displayPublished)}
              </time>
            )}
            {displayURL && (
              <>
                <span className="meta-sep">•</span>
                <a
                  href={displayURL}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="external-link"
                >
                  Open original ↗
                </a>
              </>
            )}
          </div>
        </header>

        <div className="reader-toolbar">
          <div className="btn-group">
            <button
              type="button"
              className={`btn btn-sm${isRead ? ' btn-active-read' : ''}`}
              disabled={stateBusy}
              onClick={() => void handleToggleRead()}
            >
              {isRead ? '✓ Read' : 'Mark Read'}
            </button>
            <button
              type="button"
              className={`btn btn-sm${isStarred ? ' btn-active-star' : ''}`}
              disabled={stateBusy}
              onClick={() => void handleToggleStar()}
            >
              {isStarred ? '★ Starred' : '☆ Star'}
            </button>
          </div>

          <div className="btn-group">
            <span className="reader-toolbar-label">Archive:</span>
            <button
              type="button"
              className="btn btn-sm"
              disabled={archiveBusy !== null}
              onClick={() => void handleArchive('markdown')}
            >
              {archiveBusy === 'markdown' ? 'Saving…' : 'Markdown'}
            </button>
            <button
              type="button"
              className="btn btn-sm"
              disabled={archiveBusy !== null}
              onClick={() => void handleArchive('pdf')}
            >
              {archiveBusy === 'pdf' ? 'Rendering…' : 'PDF'}
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={archiveBusy !== null}
              onClick={() => void handleArchive('both')}
            >
              {archiveBusy === 'both' ? 'Archiving…' : 'Both'}
            </button>
          </div>
        </div>

        {feedback && (
          <div
            className={`reader-feedback notice-banner ${feedback.tone}`}
            role="status"
          >
            <span>{feedback.text}</span>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => setFeedback(null)}
            >
              Dismiss
            </button>
          </div>
        )}

        <div className="reader-body">
          {loading ? (
            <div className="empty-state">
              <h3>Extracting article…</h3>
              <p>Fetching clean reader view with configured adapter rules.</p>
            </div>
          ) : error ? (
            <div className="notice-banner error" role="alert">
              <span>Failed to load reader view: {error}</span>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => setReloadTick((prev) => prev + 1)}
              >
                Retry
              </button>
            </div>
          ) : reader?.auth_expired ? (
            <div className="reader-stack">
              <div className="notice-banner error" role="alert">
                <span>
                  Publisher session cookie expired or was rejected. Update it in Vault &amp; Security to restore full text.
                </span>
              </div>
              {sanitizedHTML ? (
                <div
                  className="reader-prose"
                  dangerouslySetInnerHTML={{ __html: sanitizedHTML }}
                />
              ) : plainParagraphs.length > 0 ? (
                <div className="reader-prose">
                  {plainParagraphs.map((para, idx) => (
                    <p key={idx}>{para}</p>
                  ))}
                </div>
              ) : (
                <div className="empty-state">
                  <h3>No cached content available</h3>
                  <p>Open the original URL to read this article directly.</p>
                </div>
              )}
            </div>
          ) : sanitizedHTML ? (
            <div
              className="reader-prose"
              dangerouslySetInnerHTML={{ __html: sanitizedHTML }}
            />
          ) : plainParagraphs.length > 0 ? (
            <div className="reader-prose">
              {plainParagraphs.map((para, idx) => (
                <p key={idx}>{para}</p>
              ))}
            </div>
          ) : (
            <div className="empty-state">
              <h3>No readable text extracted</h3>
              <p>Open the original URL or check publisher adapter selectors.</p>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
