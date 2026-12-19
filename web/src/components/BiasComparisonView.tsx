import { useMemo, useState } from 'react';
import type { AppSettings, ClusterDetail, EnrichedArticle } from '../api';
import {
  LEAN_LABELS,
  RATED_LEAN_BUCKETS,
  asArray,
  formatCategoryLabel,
  formatExactTime,
  formatFactuality,
  formatPercent,
  formatRelativeTime,
  formatTimelineTime,
  getFactualityTier,
  getRatedSourceCount,
  normalizeDomain,
  normalizeLean,
  normalizeSpectrumPct,
  parseTimestampMs,
  safeExternalURL,
} from '../utils';
import SpectrumBar from './SpectrumBar';

interface BiasComparisonViewProps {
  detail: ClusterDetail | null;
  loading: boolean;
  error: string | null;
  settings: AppSettings | null;
  onBack: () => void;
  onRefresh: () => void;
  onOpenReader: (article: EnrichedArticle) => void;
  onToggleRead: (article: EnrichedArticle) => void;
  onToggleStar: (article: EnrichedArticle) => void;
  onQuickArchive: (article: EnrichedArticle) => void;
  stateBusyIds: Record<string, boolean>;
  archivingIds: Record<string, boolean>;
}

interface ArticleCardProps {
  article: EnrichedArticle;
  stateBusy: boolean;
  archiving: boolean;
  onOpenReader: (article: EnrichedArticle) => void;
  onToggleRead: (article: EnrichedArticle) => void;
  onToggleStar: (article: EnrichedArticle) => void;
  onQuickArchive: (article: EnrichedArticle) => void;
}

function ArticleCard({
  article,
  stateBusy,
  archiving,
  onOpenReader,
  onToggleRead,
  onToggleStar,
  onQuickArchive,
}: ArticleCardProps) {
  const url = safeExternalURL(article.canonical_url);
  const factualityLabel = formatFactuality(article.factuality);
  const factualityTier = getFactualityTier(article.factuality);
  const lean = normalizeLean(article.lean);
  const outlet = article.source_name || normalizeDomain(article.source_domain);
  const domain = normalizeDomain(article.source_domain);
  const isRead = Boolean(article.is_read);
  const isStarred = Boolean(article.is_starred);

  return (
    <article className={`comparison-card${isRead ? ' is-read' : ''}`}>
      <div className="comparison-card-meta">
        <span className="comparison-outlet">{outlet}</span>
        <span className="comparison-domain mono">{domain}</span>
      </div>

      <h4 className="comparison-card-headline">
        <button
          type="button"
          className="headline-reader-btn"
          onClick={() => onOpenReader(article)}
        >
          {article.headline}
        </button>
      </h4>

      {article.lead_text && (
        <p className="comparison-card-lead">{article.lead_text}</p>
      )}

      <div className="comparison-card-badges">
        {factualityLabel && (
          <span
            className={`chip factuality factuality-${factualityTier}`}
            title={`Factuality score: ${article.factuality}`}
          >
            Factuality {factualityLabel}
          </span>
        )}
        {article.is_wire_service && <span className="chip wire">Wire</span>}
        {article.paywall_hint && <span className="chip paywall">Paywall</span>}
        {lean === 'unknown' && (
          <span className="spectrum-badge unknown">{LEAN_LABELS.unknown}</span>
        )}
      </div>

      {(article.ownership || article.funding_type) && (
        <div className="comparison-disclosure">
          {article.ownership && (
            <div>
              <span className="disclosure-label">Ownership:</span> {article.ownership}
            </div>
          )}
          {article.funding_type && (
            <div>
              <span className="disclosure-label">Funding:</span> {article.funding_type}
            </div>
          )}
        </div>
      )}

      <div className="card-actions comparison-card-actions">
        <button
          type="button"
          className="btn btn-sm btn-accent-outline"
          onClick={() => onOpenReader(article)}
        >
          Read
        </button>
        <button
          type="button"
          className={`btn btn-sm${isStarred ? ' btn-active-star' : ' btn-ghost'}`}
          disabled={stateBusy}
          aria-pressed={isStarred}
          title={isStarred ? 'Remove star' : 'Star article'}
          onClick={() => onToggleStar(article)}
        >
          {isStarred ? '★' : '☆'} Star
        </button>
        <button
          type="button"
          className={`btn btn-sm${isRead ? ' btn-active-read' : ' btn-ghost'}`}
          disabled={stateBusy}
          aria-pressed={isRead}
          title={isRead ? 'Mark unread' : 'Mark read'}
          onClick={() => onToggleRead(article)}
        >
          ✓ Read
        </button>
        <button
          type="button"
          className="btn btn-sm btn-ghost"
          disabled={archiving}
          title="Archive Markdown snapshot (open Reader for PDF/Both)"
          onClick={() => onQuickArchive(article)}
        >
          {archiving ? 'Archiving…' : 'Archive'}
        </button>
      </div>

      <div className="comparison-card-footer">
        <time
          dateTime={formatExactTime(article.published_at)}
          title={formatExactTime(article.published_at)}
        >
          {formatRelativeTime(article.published_at)}
        </time>
        {url && (
          <a
            href={url}
            target="_blank"
            rel="noopener noreferrer"
            className="external-link"
          >
            Open ↗
          </a>
        )}
      </div>
    </article>
  );
}

export default function BiasComparisonView({
  detail,
  loading,
  error,
  settings,
  onBack,
  onRefresh,
  onOpenReader,
  onToggleRead,
  onToggleStar,
  onQuickArchive,
  stateBusyIds,
  archivingIds,
}: BiasComparisonViewProps) {
  const [showUnratedOverride, setShowUnratedOverride] = useState<boolean | null>(null);
  const [showReprints, setShowReprints] = useState(false);
  const [includeReprintsInTimeline, setIncludeReprintsInTimeline] = useState(false);

  const buckets = detail?.buckets;
  const unknownArticles = useMemo(
    () => asArray(buckets?.unknown),
    [buckets],
  );
  const wireReprints = useMemo(
    () => asArray(detail?.wire_reprints),
    [detail],
  );
  const ratedArticleTotal = useMemo(() => {
    if (!buckets) return 0;
    return RATED_LEAN_BUCKETS.reduce(
      (sum, key) => sum + asArray(buckets[key]).length,
      0,
    );
  }, [buckets]);

  const unratedExpanded =
    showUnratedOverride !== null
      ? showUnratedOverride
      : ratedArticleTotal === 0 && unknownArticles.length > 0;

  const timelineArticles = useMemo(() => {
    const all = asArray(detail?.articles);
    const filtered = includeReprintsInTimeline
      ? all
      : all.filter((item) => !item.is_wire_reprint);
    return [...filtered].sort((a, b) => {
      const ta = parseTimestampMs(a.published_at) ?? 0;
      const tb = parseTimestampMs(b.published_at) ?? 0;
      return ta - tb;
    });
  }, [detail, includeReprintsInTimeline]);

  if (loading && !detail) {
    return (
      <section className="comparison-view">
        <div className="comparison-toolbar">
          <button type="button" className="btn" onClick={onBack}>
            ← Back to Trending Stories
          </button>
        </div>
        <div className="empty-state">
          <h3>Loading coverage comparison…</h3>
          <p>Grouping articles across the 5-bucket political spectrum.</p>
        </div>
      </section>
    );
  }

  if (error && !detail) {
    return (
      <section className="comparison-view">
        <div className="comparison-toolbar">
          <button type="button" className="btn" onClick={onBack}>
            ← Back to Trending Stories
          </button>
          <button type="button" className="btn btn-ghost" onClick={onRefresh}>
            Retry
          </button>
        </div>
        <div className="notice-banner error" role="alert">
          <span>Failed to load cluster detail: {error}</span>
        </div>
      </section>
    );
  }

  if (!detail) {
    return null;
  }

  const { cluster } = detail;
  const entities = asArray(cluster.entities);
  const categoryLabel = formatCategoryLabel(cluster.primary_category);
  const factualityLabel = formatFactuality(cluster.avg_factuality);
  const factualityTier = getFactualityTier(cluster.avg_factuality);
  const ratedSources = getRatedSourceCount(cluster);
  const spectrum = normalizeSpectrumPct(cluster.spectrum_pct, cluster);

  const minSources = settings?.blindspot_min_sources ?? 5;
  const lowPct = settings?.blindspot_low_pct ?? 0.2;
  const highPct = settings?.blindspot_high_pct ?? 0.33;

  const blindspotTitle =
    cluster.blindspot_side === 'left'
      ? 'Left Blindspot'
      : cluster.blindspot_side === 'right'
        ? 'Right Blindspot'
        : 'Coverage Balance Check';

  const blindspotExplanation = (() => {
    if (cluster.blindspot_side === 'left') {
      return `Flagged because ${ratedSources} rated independent sources cover this story (min ${minSources}), with Left-side outlets representing ${spectrum.left}% (≤ ${formatPercent(lowPct)}) and Right-side outlets representing ${spectrum.right}% (≥ ${formatPercent(highPct)}).`;
    }
    if (cluster.blindspot_side === 'right') {
      return `Flagged because ${ratedSources} rated independent sources cover this story (min ${minSources}), with Right-side outlets representing ${spectrum.right}% (≤ ${formatPercent(lowPct)}) and Left-side outlets representing ${spectrum.left}% (≥ ${formatPercent(highPct)}).`;
    }
    if (ratedSources < minSources) {
      return `Not flagged: ${ratedSources} rated independent ${ratedSources === 1 ? 'source' : 'sources'} below the blindspot minimum of ${minSources}.`;
    }
    return `Not flagged: rated coverage is spread across Left (${spectrum.left}%), Center (${spectrum.center}%), and Right (${spectrum.right}%) without tripping the ${formatPercent(lowPct)} / ${formatPercent(highPct)} blindspot thresholds.`;
  })();

  return (
    <section className="comparison-view" aria-label="Coverage comparison">
      <div className="comparison-toolbar">
        <button type="button" className="btn" onClick={onBack}>
          ← Back to Trending Stories
        </button>
        <div className="btn-group">
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            disabled={loading}
            onClick={onRefresh}
          >
            {loading ? 'Refreshing…' : 'Refresh'}
          </button>
        </div>
      </div>

      {error && (
        <div className="notice-banner error" role="alert">
          <span>Refresh error: {error}</span>
        </div>
      )}

      <header className="panel comparison-hero">
        <div className="comparison-hero-body">
          <div className="cluster-badges">
            <span className="chip category-chip">{categoryLabel}</span>
            <span className="chip source-count-chip">
              <strong>{cluster.counted_source_count}</strong> counted{' '}
              {cluster.counted_source_count === 1 ? 'source' : 'sources'}
            </span>
            {cluster.wire_reprint_count > 0 && (
              <span className="chip wire">
                +{cluster.wire_reprint_count} wire{' '}
                {cluster.wire_reprint_count === 1 ? 'reprint' : 'reprints'} collapsed
              </span>
            )}
            {cluster.blindspot_side === 'left' && (
              <span className="chip blindspot-chip left">Left Blindspot</span>
            )}
            {cluster.blindspot_side === 'right' && (
              <span className="chip blindspot-chip right">Right Blindspot</span>
            )}
            {factualityLabel && (
              <span className={`chip factuality factuality-${factualityTier}`}>
                Avg Factuality {factualityLabel}
              </span>
            )}
            <span className="chip">
              Updated {formatRelativeTime(cluster.last_published_at)}
            </span>
          </div>

          <h2 className="comparison-title">{cluster.headline}</h2>

          {entities.length > 0 && (
            <div className="cluster-entities">
              {entities.map((entity) => (
                <span key={entity} className="entity-tag">
                  {entity}
                </span>
              ))}
            </div>
          )}

          <div className="comparison-spectrum-summary">
            <SpectrumBar
              spectrumPct={cluster.spectrum_pct}
              cluster={cluster}
              size="lg"
              showLabels
            />
          </div>

          <div
            className={`blindspot-rationale${
              cluster.blindspot_side ? ` blindspot-${cluster.blindspot_side}` : ''
            }`}
          >
            <div className="blindspot-rationale-title">{blindspotTitle}</div>
            <p className="blindspot-rationale-text">{blindspotExplanation}</p>
          </div>
        </div>
      </header>

      <div className="spectrum-columns-wrap">
        <div className="spectrum-columns" role="region" aria-label="Coverage by political lean">
          {RATED_LEAN_BUCKETS.map((bucketKey) => {
            const items = asArray(detail.buckets?.[bucketKey]);
            return (
              <div
                key={bucketKey}
                className={`spectrum-column spectrum-column-${bucketKey}`}
              >
                <div className="spectrum-column-header">
                  <span className={`spectrum-badge ${bucketKey}`}>
                    {LEAN_LABELS[bucketKey]}
                  </span>
                  <span className="spectrum-column-count">{items.length}</span>
                </div>
                <div className="spectrum-column-list">
                  {items.length === 0 ? (
                    <div className="spectrum-column-empty">
                      No {LEAN_LABELS[bucketKey].toLowerCase()} coverage
                    </div>
                  ) : (
                    items.map((article) => (
                      <ArticleCard
                        key={article.id}
                        article={article}
                        stateBusy={Boolean(stateBusyIds[article.id])}
                        archiving={Boolean(archivingIds[article.id])}
                        onOpenReader={onOpenReader}
                        onToggleRead={onToggleRead}
                        onToggleStar={onToggleStar}
                        onQuickArchive={onQuickArchive}
                      />
                    ))
                  )}
                </div>
              </div>
            );
          })}
        </div>
      </div>

      {unknownArticles.length > 0 && (
        <section className="panel disclosure-panel">
          <button
            type="button"
            className="disclosure-toggle"
            aria-expanded={unratedExpanded}
            onClick={() => setShowUnratedOverride(!unratedExpanded)}
          >
            <span className="disclosure-toggle-left">
              <span className="spectrum-badge unknown">Unrated</span>
              <span>
                {unknownArticles.length}{' '}
                {unknownArticles.length === 1 ? 'article' : 'articles'} without lean ratings
              </span>
            </span>
            <span className="disclosure-chevron">{unratedExpanded ? '▴' : '▾'}</span>
          </button>
          {unratedExpanded && (
            <div className="unrated-strip-grid">
              {unknownArticles.map((article) => (
                <ArticleCard
                  key={article.id}
                  article={article}
                  stateBusy={Boolean(stateBusyIds[article.id])}
                  archiving={Boolean(archivingIds[article.id])}
                  onOpenReader={onOpenReader}
                  onToggleRead={onToggleRead}
                  onToggleStar={onToggleStar}
                  onQuickArchive={onQuickArchive}
                />
              ))}
            </div>
          )}
        </section>
      )}

      {wireReprints.length > 0 && (
        <section className="panel disclosure-panel">
          <button
            type="button"
            className="disclosure-toggle"
            aria-expanded={showReprints}
            onClick={() => setShowReprints((prev) => !prev)}
          >
            <span className="disclosure-toggle-left">
              <span className="chip wire">Wire Reprints</span>
              <span>
                {wireReprints.length} syndicated carrying{' '}
                {wireReprints.length === 1 ? 'outlet' : 'outlets'} (collapsed from source counts)
              </span>
            </span>
            <span className="disclosure-chevron">{showReprints ? '▴' : '▾'}</span>
          </button>
          {showReprints && (
            <ul className="reprints-list">
              {wireReprints.map((reprint) => {
                const url = safeExternalURL(reprint.canonical_url);
                const domain = normalizeDomain(reprint.source_domain);
                return (
                  <li key={reprint.id} className="reprint-item">
                    <div className="reprint-item-main">
                      <span className="outlet-name">
                        {reprint.source_name || domain}
                      </span>
                      <span className="cell-sub mono">{domain}</span>
                      <span className="reprint-headline">
                        {url ? (
                          <a href={url} target="_blank" rel="noopener noreferrer">
                            {reprint.headline}
                          </a>
                        ) : (
                          reprint.headline
                        )}
                      </span>
                    </div>
                    <div className="reprint-item-meta">
                      <time
                        dateTime={formatExactTime(reprint.published_at)}
                        title={formatExactTime(reprint.published_at)}
                      >
                        {formatRelativeTime(reprint.published_at)}
                      </time>
                      {url && (
                        <a
                          href={url}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="external-link"
                        >
                          ↗
                        </a>
                      )}
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </section>
      )}

      <section className="panel">
        <div className="panel-header">
          <div>
            <h3 className="panel-title">Coverage Timeline</h3>
            <p className="panel-subtitle">
              Chronological sequence of developing coverage across outlets.
            </p>
          </div>
          {wireReprints.length > 0 && (
            <label className="field-check">
              <input
                type="checkbox"
                checked={includeReprintsInTimeline}
                onChange={(evt) => setIncludeReprintsInTimeline(evt.target.checked)}
              />
              Include wire reprints
            </label>
          )}
        </div>
        <div className="panel-body">
          {timelineArticles.length === 0 ? (
            <p className="panel-subtitle">No timeline entries available.</p>
          ) : (
            <ol className="coverage-timeline">
              {timelineArticles.map((article) => {
                const lean = normalizeLean(article.lean);
                const url = safeExternalURL(article.canonical_url);
                const factualityLabelItem = formatFactuality(article.factuality);
                return (
                  <li key={article.id} className="timeline-item">
                    <span className={`timeline-dot ${lean}`} aria-hidden="true" />
                    <div className="timeline-content">
                      <div className="timeline-meta">
                        <time
                          className="timeline-time"
                          dateTime={formatExactTime(article.published_at)}
                          title={formatExactTime(article.published_at)}
                        >
                          {formatTimelineTime(article.published_at)}
                        </time>
                        <span className="outlet-name">
                          {article.source_name || normalizeDomain(article.source_domain)}
                        </span>
                        <span className={`spectrum-badge ${lean}`}>
                          {LEAN_LABELS[lean]}
                        </span>
                        {factualityLabelItem && (
                          <span className="chip factuality">
                            {factualityLabelItem}
                          </span>
                        )}
                        {article.is_wire_reprint && (
                          <span className="chip wire">Wire Reprint</span>
                        )}
                      </div>
                      <div className="timeline-headline">
                        {url ? (
                          <a href={url} target="_blank" rel="noopener noreferrer">
                            {article.headline}
                          </a>
                        ) : (
                          article.headline
                        )}
                      </div>
                    </div>
                  </li>
                );
              })}
            </ol>
          )}
        </div>
      </section>
    </section>
  );
}
