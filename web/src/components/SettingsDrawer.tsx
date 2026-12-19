import { useEffect, useState } from 'react';
import type { FormEvent } from 'react';
import type { AppSettings } from '../api';
import { formatPercent } from '../utils';

interface SettingsDrawerProps {
  open: boolean;
  settings: AppSettings | null;
  saving: boolean;
  error: string | null;
  onClose: () => void;
  onSave: (next: AppSettings) => Promise<boolean>;
}

const DEFAULT_SETTINGS: AppSettings = {
  blindspot_min_sources: 5,
  blindspot_low_pct: 0.2,
  blindspot_high_pct: 0.33,
  min_factuality: 0,
};

export default function SettingsDrawer({
  open,
  settings,
  saving,
  error,
  onClose,
  onSave,
}: SettingsDrawerProps) {
  const [minSources, setMinSources] = useState('5');
  const [lowPct, setLowPct] = useState('0.20');
  const [highPct, setHighPct] = useState('0.33');
  const [minFactuality, setMinFactuality] = useState('0.00');
  const [validationError, setValidationError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    const base = settings ?? DEFAULT_SETTINGS;
    setMinSources(String(base.blindspot_min_sources));
    setLowPct(base.blindspot_low_pct.toFixed(2));
    setHighPct(base.blindspot_high_pct.toFixed(2));
    setMinFactuality(base.min_factuality.toFixed(2));
    setValidationError(null);
  }, [open, settings]);

  useEffect(() => {
    if (!open) return;
    const handleKey = (evt: KeyboardEvent) => {
      if (evt.key === 'Escape') {
        onClose();
      }
    };
    window.addEventListener('keydown', handleKey);
    return () => window.removeEventListener('keydown', handleKey);
  }, [open, onClose]);

  if (!open) return null;

  const parsedLow = Number(lowPct);
  const parsedHigh = Number(highPct);
  const parsedFact = Number(minFactuality);

  const handleSubmit = async (evt: FormEvent) => {
    evt.preventDefault();
    const sourcesVal = Number(minSources);
    const lowVal = Number(lowPct);
    const highVal = Number(highPct);
    const factVal = Number(minFactuality);

    if (!Number.isInteger(sourcesVal) || sourcesVal < 2) {
      setValidationError('Minimum sources must be an integer >= 2.');
      return;
    }
    if (!Number.isFinite(lowVal) || lowVal < 0 || lowVal > 0.5) {
      setValidationError('Low-side threshold must be between 0.00 and 0.50.');
      return;
    }
    if (!Number.isFinite(highVal) || highVal < 0.1 || highVal > 1.0) {
      setValidationError('High-side threshold must be between 0.10 and 1.00.');
      return;
    }
    if (lowVal >= highVal) {
      setValidationError('Low-side threshold must be smaller than high-side threshold.');
      return;
    }
    if (!Number.isFinite(factVal) || factVal < 0 || factVal > 1.0) {
      setValidationError('Default min factuality must be between 0.00 and 1.00.');
      return;
    }

    setValidationError(null);
    const ok = await onSave({
      blindspot_min_sources: sourcesVal,
      blindspot_low_pct: lowVal,
      blindspot_high_pct: highVal,
      min_factuality: factVal,
    });
    if (ok) {
      onClose();
    }
  };

  const handleResetDefaults = () => {
    setMinSources(String(DEFAULT_SETTINGS.blindspot_min_sources));
    setLowPct(DEFAULT_SETTINGS.blindspot_low_pct.toFixed(2));
    setHighPct(DEFAULT_SETTINGS.blindspot_high_pct.toFixed(2));
    setMinFactuality(DEFAULT_SETTINGS.min_factuality.toFixed(2));
    setValidationError(null);
  };

  return (
    <div
      className="modal-backdrop"
      role="presentation"
      onClick={(evt) => {
        if (evt.target === evt.currentTarget) {
          onClose();
        }
      }}
    >
      <div
        className="settings-drawer"
        role="dialog"
        aria-modal="true"
        aria-labelledby="blindspot-settings-title"
      >
        <div className="panel-header">
          <div>
            <h2 id="blindspot-settings-title" className="panel-title">
              Blindspot Settings
            </h2>
            <p className="panel-subtitle">
              Configure thresholds stored via /api/v1/settings.
            </p>
          </div>
          <button type="button" className="btn btn-ghost btn-sm" onClick={onClose}>
            Close
          </button>
        </div>

        <form className="settings-form" onSubmit={(evt) => void handleSubmit(evt)}>
          {(validationError || error) && (
            <div className="notice-banner error" role="alert">
              <span>{validationError || error}</span>
            </div>
          )}

          <div className="field">
            <label htmlFor="bs-min-sources">Minimum Rated Sources</label>
            <input
              id="bs-min-sources"
              type="number"
              min={2}
              step={1}
              value={minSources}
              onChange={(evt) => setMinSources(evt.target.value)}
              required
            />
            <span className="field-hint">
              Clusters need at least this many independent rated sources before triggering a blindspot alert.
            </span>
          </div>

          <div className="field">
            <label htmlFor="bs-low-pct">
              Low-Side Max Share{' '}
              {Number.isFinite(parsedLow) ? `(${formatPercent(parsedLow)})` : ''}
            </label>
            <input
              id="bs-low-pct"
              type="number"
              min={0}
              max={0.5}
              step={0.01}
              value={lowPct}
              onChange={(evt) => setLowPct(evt.target.value)}
              required
            />
            <span className="field-hint">
              Underrepresented side must be at or below this fraction (0.00–0.50).
            </span>
          </div>

          <div className="field">
            <label htmlFor="bs-high-pct">
              High-Side Min Share{' '}
              {Number.isFinite(parsedHigh) ? `(${formatPercent(parsedHigh)})` : ''}
            </label>
            <input
              id="bs-high-pct"
              type="number"
              min={0.1}
              max={1}
              step={0.01}
              value={highPct}
              onChange={(evt) => setHighPct(evt.target.value)}
              required
            />
            <span className="field-hint">
              Dominant side must be at or above this fraction (0.10–1.00).
            </span>
          </div>

          <div className="field">
            <label htmlFor="bs-min-fact">
              Default Min Factuality{' '}
              {Number.isFinite(parsedFact)
                ? parsedFact === 0
                  ? '(Off)'
                  : `(${formatPercent(parsedFact)})`
                : ''}
            </label>
            <input
              id="bs-min-fact"
              type="number"
              min={0}
              max={1}
              step={0.05}
              value={minFactuality}
              onChange={(evt) => setMinFactuality(evt.target.value)}
              required
            />
            <span className="field-hint">
              Filter floor used across default cluster queries (0.00 disables the floor).
            </span>
          </div>

          <div className="settings-actions">
            <button
              type="button"
              className="btn btn-ghost"
              onClick={handleResetDefaults}
            >
              Reset Defaults
            </button>
            <div className="btn-group">
              <button type="button" className="btn" onClick={onClose}>
                Cancel
              </button>
              <button type="submit" className="btn btn-primary" disabled={saving}>
                {saving ? 'Saving…' : 'Save Settings'}
              </button>
            </div>
          </div>
        </form>
      </div>
    </div>
  );
}
