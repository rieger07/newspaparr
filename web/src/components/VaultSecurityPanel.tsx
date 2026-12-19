import { useCallback, useEffect, useState } from 'react';
import type { FormEvent } from 'react';
import {
  createAPIKey,
  deleteAPIKey,
  deleteVaultSecret,
  listAPIKeys,
  listVaultSecrets,
  logoutAuth,
  putVaultSecret,
  runRetentionPrune,
  setupAuth,
} from '../api';
import type {
  APIKeyRecord,
  AuthStatus,
  CreatedAPIKey,
  RetentionRunResult,
  VaultScope,
  VaultSecretMeta,
} from '../api';
import {
  asArray,
  formatError,
  formatExactTime,
  formatRelativeTime,
} from '../utils';

interface VaultSecurityPanelProps {
  authStatus: AuthStatus | null;
  onAuthStatusChange: (next: AuthStatus | null) => void;
  onSessionLoggedOut: () => void;
}

const VAULT_SCOPES: { value: VaultScope; label: string }[] = [
  { value: 'publisher', label: 'publisher' },
  { value: 'gdrive', label: 'gdrive' },
  { value: 'smtp', label: 'smtp' },
  { value: 'ml', label: 'ml' },
  { value: 'notify', label: 'notify' },
];

const API_KEY_SCOPES = [
  { value: 'read', label: 'read' },
  { value: 'write', label: 'write' },
  { value: 'archive', label: 'archive' },
  { value: 'vault', label: 'vault' },
  { value: 'admin', label: 'admin' },
] as const;

async function copyText(text: string): Promise<boolean> {
  if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fallback below for non-HTTPS self-hosted origins.
    }
  }
  try {
    const area = document.createElement('textarea');
    area.value = text;
    area.setAttribute('readonly', 'true');
    area.style.position = 'fixed';
    area.style.opacity = '0';
    document.body.appendChild(area);
    area.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(area);
    return ok;
  } catch {
    return false;
  }
}

export default function VaultSecurityPanel({
  authStatus,
  onAuthStatusChange,
  onSessionLoggedOut,
}: VaultSecurityPanelProps) {
  // Vault state
  const [secrets, setSecrets] = useState<VaultSecretMeta[]>([]);
  const [loadingSecrets, setLoadingSecrets] = useState(true);
  const [vaultScope, setVaultScope] = useState<VaultScope>('publisher');
  const [vaultKeyName, setVaultKeyName] = useState('');
  const [vaultValue, setVaultValue] = useState('');
  const [savingSecret, setSavingSecret] = useState(false);
  const [confirmDeleteSecretId, setConfirmDeleteSecretId] = useState<string | null>(null);
  const [deletingSecretId, setDeletingSecretId] = useState<string | null>(null);
  const [vaultNotice, setVaultNotice] = useState<{ tone: 'success' | 'error'; text: string } | null>(null);

  // Auth setup / logout state
  const [setupPassword, setSetupPassword] = useState('');
  const [setupConfirm, setSetupConfirm] = useState('');
  const [settingUpAuth, setSettingUpAuth] = useState(false);
  const [loggingOut, setLoggingOut] = useState(false);
  const [authNotice, setAuthNotice] = useState<{ tone: 'success' | 'error'; text: string } | null>(null);

  // API keys state
  const [apiKeys, setApiKeys] = useState<APIKeyRecord[]>([]);
  const [loadingKeys, setLoadingKeys] = useState(true);
  const [keyName, setKeyName] = useState('');
  const [selectedScopes, setSelectedScopes] = useState<string[]>(['read']);
  const [creatingKey, setCreatingKey] = useState(false);
  const [createdKey, setCreatedKey] = useState<CreatedAPIKey | null>(null);
  const [copiedKey, setCopiedKey] = useState(false);
  const [confirmRevokeId, setConfirmRevokeId] = useState<string | null>(null);
  const [revokingId, setRevokingId] = useState<string | null>(null);

  // Retention state
  const [pruning, setPruning] = useState(false);
  const [retentionResult, setRetentionResult] = useState<RetentionRunResult | null>(null);
  const [retentionError, setRetentionError] = useState<string | null>(null);

  const loadSecrets = useCallback(async () => {
    setLoadingSecrets(true);
    try {
      const items = await listVaultSecrets();
      setSecrets(asArray(items));
    } catch (err) {
      setVaultNotice({ tone: 'error', text: `Failed to load vault metadata: ${formatError(err)}` });
    } finally {
      setLoadingSecrets(false);
    }
  }, []);

  const loadKeys = useCallback(async () => {
    setLoadingKeys(true);
    try {
      const items = await listAPIKeys();
      setApiKeys(asArray(items));
    } catch (err) {
      setAuthNotice({ tone: 'error', text: `Failed to load API keys: ${formatError(err)}` });
    } finally {
      setLoadingKeys(false);
    }
  }, []);

  useEffect(() => {
    void loadSecrets();
    void loadKeys();
  }, [loadSecrets, loadKeys]);

  const handleSaveSecret = async (evt: FormEvent) => {
    evt.preventDefault();
    const trimmedKey = vaultKeyName.trim();
    if (!trimmedKey) {
      setVaultNotice({ tone: 'error', text: 'Enter a secret key name.' });
      return;
    }
    if (!vaultValue) {
      setVaultNotice({ tone: 'error', text: 'Enter a secret value.' });
      return;
    }

    setSavingSecret(true);
    setVaultNotice(null);
    try {
      const meta = await putVaultSecret(vaultScope, trimmedKey, vaultValue);
      setVaultValue('');
      setVaultKeyName('');
      setVaultNotice({
        tone: 'success',
        text: `Saved ${meta.scope}/${meta.key_name} (v${meta.key_version}).`,
      });
      await loadSecrets();
    } catch (err) {
      setVaultNotice({ tone: 'error', text: `Failed to save secret: ${formatError(err)}` });
    } finally {
      setSavingSecret(false);
    }
  };

  const handleDeleteSecret = async (secret: VaultSecretMeta) => {
    setDeletingSecretId(secret.id);
    setVaultNotice(null);
    try {
      await deleteVaultSecret(secret.scope, secret.key_name);
      setConfirmDeleteSecretId(null);
      setVaultNotice({
        tone: 'success',
        text: `Deleted secret ${secret.scope}/${secret.key_name}.`,
      });
      await loadSecrets();
    } catch (err) {
      setVaultNotice({ tone: 'error', text: `Delete failed: ${formatError(err)}` });
    } finally {
      setDeletingSecretId(null);
    }
  };

  const handleSetupPassword = async (evt: FormEvent) => {
    evt.preventDefault();
    if (setupPassword.length < 8) {
      setAuthNotice({ tone: 'error', text: 'Admin password must be at least 8 characters.' });
      return;
    }
    if (setupPassword !== setupConfirm) {
      setAuthNotice({ tone: 'error', text: 'Passwords do not match.' });
      return;
    }
    setSettingUpAuth(true);
    setAuthNotice(null);
    try {
      const status = await setupAuth(setupPassword);
      setSetupPassword('');
      setSetupConfirm('');
      onAuthStatusChange(status);
      setAuthNotice({
        tone: 'success',
        text: 'Admin password configured. Session authentication is now active.',
      });
      await loadKeys();
    } catch (err) {
      setAuthNotice({ tone: 'error', text: `Setup failed: ${formatError(err)}` });
    } finally {
      setSettingUpAuth(false);
    }
  };

  const handleLogout = async () => {
    setLoggingOut(true);
    setAuthNotice(null);
    try {
      await logoutAuth();
      onSessionLoggedOut();
    } catch (err) {
      setAuthNotice({ tone: 'error', text: `Logout failed: ${formatError(err)}` });
      setLoggingOut(false);
    }
  };

  const toggleScope = (scope: string) => {
    setSelectedScopes((prev) =>
      prev.includes(scope) ? prev.filter((item) => item !== scope) : [...prev, scope],
    );
  };

  const handleCreateAPIKey = async (evt: FormEvent) => {
    evt.preventDefault();
    const trimmedName = keyName.trim();
    if (!trimmedName) {
      setAuthNotice({ tone: 'error', text: 'Enter a name for the API key.' });
      return;
    }
    if (selectedScopes.length === 0) {
      setAuthNotice({ tone: 'error', text: 'Select at least one scope.' });
      return;
    }

    setCreatingKey(true);
    setAuthNotice(null);
    setCopiedKey(false);
    try {
      const created = await createAPIKey(trimmedName, selectedScopes);
      setCreatedKey(created);
      setKeyName('');
      setAuthNotice({
        tone: 'success',
        text: `Created API key "${created.name}". Copy the plaintext value now.`,
      });
      await loadKeys();
    } catch (err) {
      setAuthNotice({ tone: 'error', text: `Could not create API key: ${formatError(err)}` });
    } finally {
      setCreatingKey(false);
    }
  };

  const handleCopyPlaintext = async () => {
    if (!createdKey) return;
    const ok = await copyText(createdKey.plaintext);
    if (ok) {
      setCopiedKey(true);
    } else {
      setAuthNotice({ tone: 'error', text: 'Clipboard copy failed. Select and copy manually.' });
    }
  };

  const handleRevokeKey = async (key: APIKeyRecord) => {
    setRevokingId(key.id);
    setAuthNotice(null);
    try {
      await deleteAPIKey(key.id);
      setConfirmRevokeId(null);
      if (createdKey?.id === key.id) {
        setCreatedKey(null);
      }
      setAuthNotice({ tone: 'success', text: `Revoked API key "${key.name}".` });
      await loadKeys();
    } catch (err) {
      setAuthNotice({ tone: 'error', text: `Revoke failed: ${formatError(err)}` });
    } finally {
      setRevokingId(null);
    }
  };

  const handleRunRetention = async () => {
    setPruning(true);
    setRetentionError(null);
    try {
      const result = await runRetentionPrune();
      setRetentionResult(result);
    } catch (err) {
      setRetentionError(formatError(err));
    } finally {
      setPruning(false);
    }
  };

  const authMode = authStatus?.mode ?? 'none';

  return (
    <div className="security-stack">
      {/* Encrypted Credential Vault */}
      <section className="panel" aria-label="Encrypted credential vault">
        <div className="panel-header">
          <div>
            <h2 className="panel-title">Encrypted Credential Vault</h2>
            <p className="panel-subtitle">
              Write-only AES-256-GCM credential storage. Secret values are never sent back to the browser.
            </p>
          </div>
          <button
            type="button"
            className="btn btn-sm"
            disabled={loadingSecrets}
            onClick={() => void loadSecrets()}
          >
            Refresh
          </button>
        </div>

        <div className="panel-body">
          {vaultNotice && (
            <div className={`notice-banner ${vaultNotice.tone} notice-mb`} role="status">
              <span>{vaultNotice.text}</span>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setVaultNotice(null)}
              >
                Dismiss
              </button>
            </div>
          )}

          <form className="form-grid" onSubmit={(evt) => void handleSaveSecret(evt)}>
            <div className="field">
              <label htmlFor="vault-scope">Scope</label>
              <select
                id="vault-scope"
                value={vaultScope}
                onChange={(evt) => setVaultScope(evt.target.value as VaultScope)}
              >
                {VAULT_SCOPES.map((item) => (
                  <option key={item.value} value={item.value}>
                    {item.label}
                  </option>
                ))}
              </select>
            </div>

            <div className="field">
              <label htmlFor="vault-key-name">Key Name</label>
              <input
                id="vault-key-name"
                type="text"
                className="mono"
                placeholder="publisher.nyt.cookie"
                value={vaultKeyName}
                onChange={(evt) => setVaultKeyName(evt.target.value)}
                required
              />
              <div className="field-hint">
                Quick fill:{' '}
                <button
                  type="button"
                  className="quick-fill-btn mono"
                  onClick={() => {
                    setVaultScope('publisher');
                    setVaultKeyName('publisher.nyt.cookie');
                  }}
                >
                  publisher.nyt.cookie
                </button>
              </div>
            </div>

            <div className="field field-wide">
              <label htmlFor="vault-value">Secret Value (write-only)</label>
              <input
                id="vault-value"
                type="password"
                autoComplete="new-password"
                placeholder="Paste cookie header, API token, or JSON credential"
                value={vaultValue}
                onChange={(evt) => setVaultValue(evt.target.value)}
                required
              />
              <span className="field-hint">
                Submitting an existing scope and key name rotates the stored secret version.
              </span>
            </div>

            <div>
              <button type="submit" className="btn btn-primary" disabled={savingSecret}>
                {savingSecret ? 'Encrypting…' : 'Save / Rotate Secret'}
              </button>
            </div>
          </form>
        </div>

        <div className="table-wrap">
          {loadingSecrets && secrets.length === 0 ? (
            <div className="panel-body">Loading vault metadata…</div>
          ) : secrets.length === 0 ? (
            <div className="panel-body">
              <p className="panel-subtitle">No secrets stored in the vault yet.</p>
            </div>
          ) : (
            <table className="data-table">
              <thead>
                <tr>
                  <th>Scope</th>
                  <th>Key Name</th>
                  <th>Version</th>
                  <th>Updated</th>
                  <th>Created</th>
                  <th>Actions</th>
                </tr>
              </thead>
              <tbody>
                {secrets.map((secret) => {
                  const isConfirming = confirmDeleteSecretId === secret.id;
                  const isDeleting = deletingSecretId === secret.id;
                  return (
                    <tr key={secret.id}>
                      <td>
                        <span className="chip mono">{secret.scope}</span>
                      </td>
                      <td className="mono">{secret.key_name}</td>
                      <td>
                        <span className="chip mono">v{secret.key_version}</span>
                      </td>
                      <td>
                        <time
                          dateTime={formatExactTime(secret.updated_at)}
                          title={formatExactTime(secret.updated_at)}
                        >
                          {formatRelativeTime(secret.updated_at)}
                        </time>
                      </td>
                      <td>
                        <time
                          dateTime={formatExactTime(secret.created_at)}
                          title={formatExactTime(secret.created_at)}
                        >
                          {formatRelativeTime(secret.created_at)}
                        </time>
                      </td>
                      <td>
                        <div className="btn-group">
                          {isConfirming ? (
                            <>
                              <button
                                type="button"
                                className="btn btn-danger btn-sm"
                                disabled={isDeleting}
                                onClick={() => void handleDeleteSecret(secret)}
                              >
                                {isDeleting ? 'Deleting…' : 'Confirm'}
                              </button>
                              <button
                                type="button"
                                className="btn btn-ghost btn-sm"
                                disabled={isDeleting}
                                onClick={() => setConfirmDeleteSecretId(null)}
                              >
                                Cancel
                              </button>
                            </>
                          ) : (
                            <button
                              type="button"
                              className="btn btn-ghost btn-sm"
                              disabled={isDeleting}
                              onClick={() => setConfirmDeleteSecretId(secret.id)}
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

      {/* Authentication & API Keys */}
      <section className="panel" aria-label="Authentication and API keys">
        <div className="panel-header">
          <div>
            <h2 className="panel-title">Authentication &amp; API Keys</h2>
            <p className="panel-subtitle">
              Manage admin password protection, active sessions, and scoped API keys.
            </p>
          </div>
          <div className="btn-group">
            <span className={`chip mono${authMode === 'none' ? ' warn' : ' ok'}`}>
              mode: {authMode}
            </span>
            {authStatus?.user && (
              <span className="chip mono">
                {authStatus.user.username} ({authStatus.user.role})
              </span>
            )}
            {authMode === 'session' && (
              <button
                type="button"
                className="btn btn-sm"
                disabled={loggingOut}
                onClick={() => void handleLogout()}
              >
                {loggingOut ? 'Logging out…' : 'Log Out'}
              </button>
            )}
          </div>
        </div>

        <div className="panel-body security-section-stack">
          {authNotice && (
            <div className={`notice-banner ${authNotice.tone}`} role="status">
              <span>{authNotice.text}</span>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setAuthNotice(null)}
              >
                Dismiss
              </button>
            </div>
          )}

          {authMode === 'none' && (
            <div className="auth-setup-box">
              <div className="auth-setup-header">
                <h3 className="subsection-title">Enable Admin Password</h3>
                <p className="panel-subtitle">
                  Open local mode is active. Set an admin password to require authentication.
                </p>
              </div>
              <form className="form-grid" onSubmit={(evt) => void handleSetupPassword(evt)}>
                <div className="field">
                  <label htmlFor="setup-admin-password">Admin Password</label>
                  <input
                    id="setup-admin-password"
                    type="password"
                    autoComplete="new-password"
                    minLength={8}
                    placeholder="At least 8 characters"
                    value={setupPassword}
                    onChange={(evt) => setSetupPassword(evt.target.value)}
                    required
                  />
                </div>
                <div className="field">
                  <label htmlFor="setup-admin-confirm">Confirm Password</label>
                  <input
                    id="setup-admin-confirm"
                    type="password"
                    autoComplete="new-password"
                    minLength={8}
                    placeholder="Repeat password"
                    value={setupConfirm}
                    onChange={(evt) => setSetupConfirm(evt.target.value)}
                    required
                  />
                </div>
                <div>
                  <button type="submit" className="btn btn-primary" disabled={settingUpAuth}>
                    {settingUpAuth ? 'Saving…' : 'Set Admin Password'}
                  </button>
                </div>
              </form>
            </div>
          )}

          <div className="api-key-create-box">
            <h3 className="subsection-title">Create Scoped API Key</h3>
            <form className="form-grid" onSubmit={(evt) => void handleCreateAPIKey(evt)}>
              <div className="field field-wide">
                <label htmlFor="api-key-name">Key Name</label>
                <input
                  id="api-key-name"
                  type="text"
                  placeholder="e.g. Home Assistant or backup-script"
                  value={keyName}
                  onChange={(evt) => setKeyName(evt.target.value)}
                  required
                />
              </div>

              <div className="field field-wide">
                <span className="field-label">Scopes</span>
                <div className="scope-checkbox-grid">
                  {API_KEY_SCOPES.map((scope) => (
                    <label key={scope.value} className="field-check mono">
                      <input
                        type="checkbox"
                        checked={selectedScopes.includes(scope.value)}
                        onChange={() => toggleScope(scope.value)}
                      />
                      {scope.label}
                    </label>
                  ))}
                </div>
              </div>

              <div>
                <button type="submit" className="btn btn-primary" disabled={creatingKey}>
                  {creatingKey ? 'Creating…' : 'Create API Key'}
                </button>
              </div>
            </form>

            {createdKey && (
              <div className="secret-reveal-box" role="alert">
                <div className="secret-reveal-head">
                  <strong>Copy this API key now — it will not be shown again.</strong>
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    onClick={() => {
                      setCreatedKey(null);
                      setCopiedKey(false);
                    }}
                  >
                    Dismiss
                  </button>
                </div>
                <div className="secret-reveal-row">
                  <code className="secret-plaintext mono">{createdKey.plaintext}</code>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    onClick={() => void handleCopyPlaintext()}
                  >
                    {copiedKey ? 'Copied!' : 'Copy'}
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>

        <div className="table-wrap">
          {loadingKeys && apiKeys.length === 0 ? (
            <div className="panel-body">Loading API keys…</div>
          ) : apiKeys.length === 0 ? (
            <div className="panel-body">
              <p className="panel-subtitle">No API keys created yet.</p>
            </div>
          ) : (
            <table className="data-table">
              <thead>
                <tr>
                  <th>Name</th>
                  <th>Prefix</th>
                  <th>Scopes</th>
                  <th>Last Used</th>
                  <th>Expires</th>
                  <th>Created</th>
                  <th>Actions</th>
                </tr>
              </thead>
              <tbody>
                {apiKeys.map((key) => {
                  const isConfirming = confirmRevokeId === key.id;
                  const isRevoking = revokingId === key.id;
                  return (
                    <tr key={key.id}>
                      <td className="cell-primary">{key.name}</td>
                      <td className="mono">{key.key_prefix}…</td>
                      <td>
                        <div className="domain-list">
                          {asArray(key.scopes).map((scope) => (
                            <span key={scope} className="chip mono">
                              {scope}
                            </span>
                          ))}
                        </div>
                      </td>
                      <td>
                        {key.last_used_at ? (
                          <time
                            dateTime={formatExactTime(key.last_used_at)}
                            title={formatExactTime(key.last_used_at)}
                          >
                            {formatRelativeTime(key.last_used_at)}
                          </time>
                        ) : (
                          'Never'
                        )}
                      </td>
                      <td>
                        {key.expires_at ? (
                          <time
                            dateTime={formatExactTime(key.expires_at)}
                            title={formatExactTime(key.expires_at)}
                          >
                            {formatRelativeTime(key.expires_at)}
                          </time>
                        ) : (
                          'Never'
                        )}
                      </td>
                      <td>
                        <time
                          dateTime={formatExactTime(key.created_at)}
                          title={formatExactTime(key.created_at)}
                        >
                          {formatRelativeTime(key.created_at)}
                        </time>
                      </td>
                      <td>
                        <div className="btn-group">
                          {isConfirming ? (
                            <>
                              <button
                                type="button"
                                className="btn btn-danger btn-sm"
                                disabled={isRevoking}
                                onClick={() => void handleRevokeKey(key)}
                              >
                                {isRevoking ? 'Revoking…' : 'Confirm'}
                              </button>
                              <button
                                type="button"
                                className="btn btn-ghost btn-sm"
                                disabled={isRevoking}
                                onClick={() => setConfirmRevokeId(null)}
                              >
                                Cancel
                              </button>
                            </>
                          ) : (
                            <button
                              type="button"
                              className="btn btn-ghost btn-sm"
                              disabled={isRevoking}
                              onClick={() => setConfirmRevokeId(key.id)}
                            >
                              Revoke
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

      {/* Storage Retention */}
      <section className="panel" aria-label="Storage retention">
        <div className="panel-header">
          <div>
            <h2 className="panel-title">Storage Retention</h2>
            <p className="panel-subtitle">
              Prune expired articles, empty clusters, stale sessions, and completed background jobs.
            </p>
          </div>
          <button
            type="button"
            className="btn btn-primary"
            disabled={pruning}
            onClick={() => void handleRunRetention()}
          >
            {pruning ? 'Pruning…' : 'Run Retention Prune Now'}
          </button>
        </div>

        {(retentionError || retentionResult) && (
          <div className="panel-body">
            {retentionError && (
              <div className="notice-banner error" role="alert">
                <span>Retention prune failed: {retentionError}</span>
              </div>
            )}
            {retentionResult && (
              <div className="retention-result-grid" role="status">
                <div className="retention-stat">
                  <span className="retention-stat-value">{retentionResult.articles_deleted}</span>
                  <span className="retention-stat-label">Articles deleted</span>
                </div>
                <div className="retention-stat">
                  <span className="retention-stat-value">{retentionResult.clusters_deleted}</span>
                  <span className="retention-stat-label">Clusters deleted</span>
                </div>
                <div className="retention-stat">
                  <span className="retention-stat-value">{retentionResult.sessions_deleted}</span>
                  <span className="retention-stat-label">Sessions deleted</span>
                </div>
                <div className="retention-stat">
                  <span className="retention-stat-value">{retentionResult.jobs_deleted}</span>
                  <span className="retention-stat-label">Jobs deleted</span>
                </div>
              </div>
            )}
          </div>
        )}
      </section>
    </div>
  );
}
