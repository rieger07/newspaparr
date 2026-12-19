import { useState } from 'react';
import { deleteArchive, getArchiveDownloadURL } from '../api';
import type { ArchiveRecord } from '../api';
import {
  formatBytes,
  formatError,
  formatExactTime,
  formatRelativeTime,
} from '../utils';

interface ArchivesPanelProps {
  archives: ArchiveRecord[];
  loading: boolean;
  onRefresh: () => void;
  onDeleted: (archiveId: string) => void;
}

function getStatusTone(status: string): string {
  const normalized = status.trim().toLowerCase();
  if (normalized === 'completed' || normalized === 'ready' || normalized === 'done') {
    return 'ok';
  }
  if (normalized === 'failed' || normalized === 'error') {
    return 'err';
  }
  if (
    normalized === 'queued' ||
    normalized === 'pending' ||
    normalized === 'processing' ||
    normalized === 'running'
  ) {
    return 'warn';
  }
  return '';
}

function formatFormatLabel(format: string): string {
  const normalized = format.trim().toLowerCase();
  if (normalized === 'markdown') return 'Markdown';
  if (normalized === 'pdf') return 'PDF';
  if (normalized === 'both') return 'MD + PDF';
  return format;
}

export default function ArchivesPanel({
  archives,
  loading,
  onRefresh,
  onDeleted,
}: ArchivesPanelProps) {
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [deletingIds, setDeletingIds] = useState<Record<string, boolean>>({});
  const [feedback, setFeedback] = useState<{ tone: 'success' | 'error'; text: string } | null>(null);

  const handleDelete = async (archive: ArchiveRecord) => {
    setDeletingIds((prev) => ({ ...prev, [archive.id]: true }));
    setFeedback(null);
    try {
      await deleteArchive(archive.id);
      setConfirmDeleteId(null);
      onDeleted(archive.id);
      setFeedback({
        tone: 'success',
        text: `Deleted archive for "${archive.article_headline || archive.article_id}".`,
      });
    } catch (err) {
      setFeedback({ tone: 'error', text: `Delete failed: ${formatError(err)}` });
    } finally {
      setDeletingIds((prev) => ({ ...prev, [archive.id]: false }));
    }
  };

  return (
    <section className="panel" aria-label="Article archives">
      <div className="panel-header">
        <div>
          <h2 className="panel-title">Article Archives</h2>
          <p className="panel-subtitle">
            Local Markdown and Typst PDF snapshots stored with SHA-256 checksums.
          </p>
        </div>
        <div className="btn-group">
          <span className="result-meta">
            {archives.length} archive{archives.length === 1 ? '' : 's'}
          </span>
          <button
            type="button"
            className="btn btn-sm"
            disabled={loading}
            onClick={onRefresh}
          >
            {loading ? 'Refreshing…' : 'Refresh'}
          </button>
        </div>
      </div>

      {feedback && (
        <div className="panel-body panel-body-tight">
          <div className={`notice-banner ${feedback.tone}`} role="status">
            <span>{feedback.text}</span>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => setFeedback(null)}
            >
              Dismiss
            </button>
          </div>
        </div>
      )}

      <div className="table-wrap">
        {loading && archives.length === 0 ? (
          <div className="panel-body">Loading archives…</div>
        ) : archives.length === 0 ? (
          <div className="panel-body">
            <div className="empty-state">
              <h3>No archives yet</h3>
              <p>
                Use the Archive button on any article card or inside Reader Mode to save a Markdown or PDF copy.
              </p>
            </div>
          </div>
        ) : (
          <table className="data-table">
            <thead>
              <tr>
                <th>Article</th>
                <th>Outlet</th>
                <th>Format &amp; Status</th>
                <th>Size</th>
                <th>Updated</th>
                <th>Actions</th>
              </tr>
            </thead>
            <tbody>
              {archives.map((archive) => {
                const statusLower = archive.status.trim().toLowerCase();
                const statusTone = getStatusTone(archive.status);
                const formatLower = archive.format.trim().toLowerCase();
                const hasMarkdown =
                  Boolean(archive.markdown_path) ||
                  (statusLower === 'completed' &&
                    (formatLower === 'markdown' || formatLower === 'both'));
                const hasPDF =
                  Boolean(archive.pdf_path) ||
                  (statusLower === 'completed' &&
                    (formatLower === 'pdf' || formatLower === 'both'));
                const isConfirming = confirmDeleteId === archive.id;
                const isDeleting = Boolean(deletingIds[archive.id]);
                const timestamp = archive.updated_at || archive.created_at;

                return (
                  <tr key={archive.id}>
                    <td>
                      <div className="cell-primary">
                        {archive.article_headline || 'Untitled article'}
                      </div>
                      {archive.content_sha256 && (
                        <div className="cell-sub mono" title={archive.content_sha256}>
                          sha256: {archive.content_sha256.slice(0, 12)}…
                        </div>
                      )}
                      {archive.error_message && (
                        <div className="cell-error">{archive.error_message}</div>
                      )}
                    </td>
                    <td>{archive.source_name || '—'}</td>
                    <td>
                      <div className="btn-group">
                        <span className="chip">{formatFormatLabel(archive.format)}</span>
                        <span className={`chip ${statusTone}`}>{archive.status}</span>
                      </div>
                    </td>
                    <td className="mono">{formatBytes(archive.total_bytes)}</td>
                    <td>
                      <time
                        dateTime={formatExactTime(timestamp)}
                        title={formatExactTime(timestamp)}
                      >
                        {formatRelativeTime(timestamp)}
                      </time>
                    </td>
                    <td>
                      <div className="btn-group">
                        {hasMarkdown && (
                          <a
                            href={getArchiveDownloadURL(archive.id, 'markdown')}
                            className="btn btn-sm"
                            download
                          >
                            .md
                          </a>
                        )}
                        {hasPDF && (
                          <a
                            href={getArchiveDownloadURL(archive.id, 'pdf')}
                            className="btn btn-sm"
                            download
                          >
                            .pdf
                          </a>
                        )}
                        {isConfirming ? (
                          <>
                            <button
                              type="button"
                              className="btn btn-danger btn-sm"
                              disabled={isDeleting}
                              onClick={() => void handleDelete(archive)}
                            >
                              {isDeleting ? 'Deleting…' : 'Confirm'}
                            </button>
                            <button
                              type="button"
                              className="btn btn-ghost btn-sm"
                              disabled={isDeleting}
                              onClick={() => setConfirmDeleteId(null)}
                            >
                              Cancel
                            </button>
                          </>
                        ) : (
                          <button
                            type="button"
                            className="btn btn-ghost btn-sm"
                            disabled={isDeleting}
                            onClick={() => setConfirmDeleteId(archive.id)}
                          >
                            Delete
                          </button>
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
    </section>
  );
}
