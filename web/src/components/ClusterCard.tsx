import type { ClusterSummary } from '../api';
import {
  asArray,
  formatCategoryLabel,
  formatExactTime,
  formatFactuality,
  formatRelativeTime,
  getFactualityTier,
} from '../utils';
import SpectrumBar from './SpectrumBar';

interface ClusterCardProps {
  cluster: ClusterSummary;
  onCompare: (clusterId: string) => void;
}

const MAX_VISIBLE_ENTITIES = 5;
const MAX_VISIBLE_SOURCES = 4;

export default function ClusterCard({ cluster, onCompare }: ClusterCardProps) {
  const entities = asArray(cluster.entities);
  const visibleEntities = entities.slice(0, MAX_VISIBLE_ENTITIES);
  const hiddenEntityCount = Math.max(0, entities.length - visibleEntities.length);

  const topSources = asArray(cluster.top_sources);
  const visibleSources = topSources.slice(0, MAX_VISIBLE_SOURCES);
  const extraSourceCount = Math.max(
    0,
    cluster.counted_source_count - visibleSources.length,
  );

  const factualityLabel = formatFactuality(cluster.avg_factuality);
  const factualityTier = getFactualityTier(cluster.avg_factuality);
  const categoryLabel = formatCategoryLabel(cluster.primary_category);
  const blindspot = cluster.blindspot_side;
  const sourceWord = cluster.counted_source_count === 1 ? 'source' : 'sources';
  const reprintWord = cluster.wire_reprint_count === 1 ? 'wire reprint' : 'wire reprints';

  return (
    <article
      className={`cluster-card${blindspot ? ` blindspot-${blindspot}` : ''}`}
      data-cluster-id={cluster.id}
    >
      <div className="cluster-card-top">
        <div className="cluster-badges">
          <span className="chip category-chip">{categoryLabel}</span>
          <span
            className="chip source-count-chip"
            title={`${cluster.counted_source_count} counted independent ${sourceWord} (${cluster.article_count} total articles)`}
          >
            <strong>{cluster.counted_source_count}</strong> {sourceWord}
          </span>
          {cluster.wire_reprint_count > 0 && (
            <span
              className="chip wire"
              title="Verbatim wire reprints collapsed to avoid double-counting"
            >
              +{cluster.wire_reprint_count} {reprintWord}
            </span>
          )}
          {blindspot === 'left' && (
            <span className="chip blindspot-chip left">
              Left Blindspot
            </span>
          )}
          {blindspot === 'right' && (
            <span className="chip blindspot-chip right">
              Right Blindspot
            </span>
          )}
          {factualityLabel && (
            <span
              className={`chip factuality factuality-${factualityTier}`}
              title={`Average factuality score across rated sources: ${cluster.avg_factuality}`}
            >
              Factuality {factualityLabel}
            </span>
          )}
        </div>

        <time
          className="cluster-timestamp"
          dateTime={formatExactTime(cluster.last_published_at)}
          title={formatExactTime(cluster.last_published_at)}
        >
          {formatRelativeTime(cluster.last_published_at)}
        </time>
      </div>

      <h2 className="cluster-headline">
        <button
          type="button"
          className="cluster-headline-btn"
          onClick={() => onCompare(cluster.id)}
        >
          {cluster.headline}
        </button>
      </h2>

      {visibleEntities.length > 0 && (
        <div className="cluster-entities" aria-label="Story entities">
          {visibleEntities.map((entity) => (
            <span key={entity} className="entity-tag">
              {entity}
            </span>
          ))}
          {hiddenEntityCount > 0 && (
            <span className="entity-tag entity-more">+{hiddenEntityCount}</span>
          )}
        </div>
      )}

      <div className="cluster-spectrum-row">
        <SpectrumBar
          spectrumPct={cluster.spectrum_pct}
          cluster={cluster}
          size="sm"
          showLabels
        />
      </div>

      <div className="cluster-card-footer">
        <div className="cluster-sources-line">
          {visibleSources.length > 0 ? (
            <>
              <span className="cluster-sources-label">Sources:</span>{' '}
              <span>{visibleSources.join(', ')}</span>
              {extraSourceCount > 0 && (
                <span className="cluster-sources-more">
                  {' '}
                  +{extraSourceCount} more
                </span>
              )}
            </>
          ) : (
            <span className="cluster-sources-label">
              {cluster.article_count} article{cluster.article_count === 1 ? '' : 's'} clustered
            </span>
          )}
        </div>

        <button
          type="button"
          className="btn btn-primary btn-sm cluster-compare-btn"
          onClick={() => onCompare(cluster.id)}
        >
          Compare Coverage
        </button>
      </div>
    </article>
  );
}
