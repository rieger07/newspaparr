import type { ClusterSummary, SpectrumPct } from '../api';
import { normalizeSpectrumPct } from '../utils';

interface SpectrumBarProps {
  spectrumPct?: SpectrumPct | null;
  cluster?: ClusterSummary;
  size?: 'sm' | 'lg';
  showLabels?: boolean;
}

export default function SpectrumBar({
  spectrumPct,
  cluster,
  size = 'sm',
  showLabels = true,
}: SpectrumBarProps) {
  const { left, center, right, hasData } = normalizeSpectrumPct(spectrumPct, cluster);
  const labelText = hasData
    ? `Left ${left}%, Center ${center}%, Right ${right}%`
    : 'No rated sources yet';

  const total = left + center + right;
  const leftWidth = total > 0 ? (left / total) * 100 : 0;
  const centerWidth = total > 0 ? (center / total) * 100 : 0;
  const rightWidth = total > 0 ? (right / total) * 100 : 0;

  return (
    <div className={`spectrum-meter spectrum-meter-${size}`}>
      <div
        className="spectrum-track"
        role="img"
        aria-label={`Coverage spectrum: ${labelText}`}
        title={labelText}
      >
        {hasData ? (
          <>
            {leftWidth > 0 && (
              <span
                className="spectrum-seg spectrum-seg-left"
                style={{ width: `${leftWidth}%` }}
              />
            )}
            {centerWidth > 0 && (
              <span
                className="spectrum-seg spectrum-seg-center"
                style={{ width: `${centerWidth}%` }}
              />
            )}
            {rightWidth > 0 && (
              <span
                className="spectrum-seg spectrum-seg-right"
                style={{ width: `${rightWidth}%` }}
              />
            )}
          </>
        ) : (
          <span className="spectrum-seg spectrum-seg-empty" style={{ width: '100%' }} />
        )}
      </div>

      {showLabels && (
        <div className="spectrum-legend">
          {hasData ? (
            <>
              <span className="spectrum-legend-item left">
                <span className="spectrum-dot left" aria-hidden="true" />
                Left {left}%
              </span>
              <span className="spectrum-legend-item center">
                <span className="spectrum-dot center" aria-hidden="true" />
                Center {center}%
              </span>
              <span className="spectrum-legend-item right">
                <span className="spectrum-dot right" aria-hidden="true" />
                Right {right}%
              </span>
            </>
          ) : (
            <span className="spectrum-legend-empty">Unrated coverage</span>
          )}
        </div>
      )}
    </div>
  );
}
