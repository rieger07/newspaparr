import { useCallback, useEffect, useState } from 'react';
import type { FormEvent } from 'react';
import {
  createAPIKey,
  createUser,
  deleteAPIKey,
  deleteUser,
  deleteVaultSecret,
  disableTOTP,
  enrollTOTP,
  listAPIKeys,
  listUsers,
  listVaultSecrets,
  logoutAuth,
  putVaultSecret,
  runRetentionPrune,
  setupAuth,
  updateSettings,
  updateUser,
  verifyTOTP,
} from '../api';
import type {
  APIKeyRecord,
  AppSettings,
  AuthStatus,
  CreatedAPIKey,
  HealthResponse,
  RetentionRunResult,
  TOTPEnrollResult,
  UserRecord,
  UserRole,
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
  health?: HealthResponse | null;
  settings?: AppSettings | null;
  onSettingsUpdated?: (s: AppSettings) => void;
  onAuthChanged?: () => void;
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
  health,
  settings,
  onSettingsUpdated,
  onAuthChanged,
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

  // Retention & extensions state
  const [pruning, setPruning] = useState(false);
  const [retentionResult, setRetentionResult] = useState<RetentionRunResult | null>(null);
  const [retentionError, setRetentionError] = useState<string | null>(null);
  const [retentionDaysDraft, setRetentionDaysDraft] = useState(
    settings?.retention_days !== undefined ? String(settings.retention_days) : '',
  );
  const [mlHeadlinesEnabled, setMlHeadlinesEnabled] = useState(
    Boolean(settings?.ml_headlines_enabled),
  );
  const [savingExtensionSettings, setSavingExtensionSettings] = useState(false);
  const [extensionNotice, setExtensionNotice] = useState<{
    tone: 'success' | 'error';
    text: string;
  } | null>(null);

  // TOTP 2FA state
  const [totpEnrollment, setTotpEnrollment] = useState<TOTPEnrollResult | null>(null);
  const [totpCode, setTotpCode] = useState('');
  const [totpDisableCode, setTotpDisableCode] = useState('');
  const [totpBusy, setTotpBusy] = useState(false);
  const [copiedTotpField, setCopiedTotpField] = useState<'secret' | 'uri' | null>(null);
  const [totpNotice, setTotpNotice] = useState<{
    tone: 'success' | 'error';
    text: string;
  } | null>(null);

  // Multi-user management state
  const [users, setUsers] = useState<UserRecord[]>([]);
  const [loadingUsers, setLoadingUsers] = useState(false);
  const [newUsername, setNewUsername] = useState('');
  const [newEmail, setNewEmail] = useState('');
  const [newUserPassword, setNewUserPassword] = useState('');
  const [newUserRole, setNewUserRole] = useState<UserRole>('user');
  const [creatingUser, setCreatingUser] = useState(false);
  const [updatingUserId, setUpdatingUserId] = useState<string | null>(null);
  const [confirmDeleteUserId, setConfirmDeleteUserId] = useState<string | null>(null);
  const [deletingUserId, setDeletingUserId] = useState<string | null>(null);
  const [usersNotice, setUsersNotice] = useState<{
    tone: 'success' | 'error';
    text: string;
  } | null>(null);

  const authMode = authStatus?.mode ?? 'none';
  const showTOTP = Boolean(
    authStatus &&
      (authStatus.mode === 'session' || (authStatus.auth_required && authStatus.user)),
  );
  const isAdmin = authStatus?.user?.role === 'admin';
  const totpEnabled = Boolean(authStatus?.totp_enabled);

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

  const loadUsers = useCallback(async () => {
    setLoadingUsers(true);
    try {
      const items = await listUsers();
      setUsers(asArray(items));
    } catch (err) {
      setUsersNotice({ tone: 'error', text: `Failed to load users: ${formatError(err)}` });
    } finally {
      setLoadingUsers(false);
    }
  }, []);

  useEffect(() => {
    void loadSecrets();
    void loadKeys();
  }, [loadSecrets, loadKeys]);

  useEffect(() => {
    if (!isAdmin) return;
    void loadUsers();
  }, [isAdmin, loadUsers]);

  useEffect(() => {
    if (settings?.retention_days !== undefined) {
      setRetentionDaysDraft(String(settings.retention_days));
    }
    setMlHeadlinesEnabled(Boolean(settings?.ml_headlines_enabled));
  }, [settings?.retention_days, settings?.ml_headlines_enabled]);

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

  const handleSaveRetentionDays = async (evt: FormEvent) => {
    evt.preventDefault();
    const parsed = Number(retentionDaysDraft.trim());
    if (!Number.isInteger(parsed) || parsed < 1) {
      setExtensionNotice({
        tone: 'error',
        text: 'Retention days must be a positive integer.',
      });
      return;
    }
    setSavingExtensionSettings(true);
    setExtensionNotice(null);
    try {
      const updated = await updateSettings({ retention_days: parsed });
      setRetentionDaysDraft(
        updated.retention_days !== undefined ? String(updated.retention_days) : String(parsed),
      );
      onSettingsUpdated?.(updated);
      setExtensionNotice({
        tone: 'success',
        text: `Updated retention window to ${parsed} day${parsed === 1 ? '' : 's'}.`,
      });
    } catch (err) {
      setExtensionNotice({
        tone: 'error',
        text: `Failed to update retention days: ${formatError(err)}`,
      });
    } finally {
      setSavingExtensionSettings(false);
    }
  };

  const handleToggleMLHeadlines = async (nextValue: boolean) => {
    setSavingExtensionSettings(true);
    setExtensionNotice(null);
    try {
      const updated = await updateSettings({ ml_headlines_enabled: nextValue });
      setMlHeadlinesEnabled(Boolean(updated.ml_headlines_enabled));
      onSettingsUpdated?.(updated);
      setExtensionNotice({
        tone: 'success',
        text: `ML synthesized headlines ${updated.ml_headlines_enabled ? 'enabled' : 'disabled'}.`,
      });
    } catch (err) {
      setExtensionNotice({
        tone: 'error',
        text: `Failed to update ML headline setting: ${formatError(err)}`,
      });
    } finally {
      setSavingExtensionSettings(false);
    }
  };

  const handleEnrollTOTP = async () => {
    setTotpBusy(true);
    setTotpNotice(null);
    setCopiedTotpField(null);
    try {
      const result = await enrollTOTP();
      setTotpEnrollment(result);
      setTotpCode('');
    } catch (err) {
      setTotpNotice({ tone: 'error', text: `Failed to start 2FA enrollment: ${formatError(err)}` });
    } finally {
      setTotpBusy(false);
    }
  };

  const handleCopyTotpField = async (field: 'secret' | 'uri', value: string) => {
    const ok = await copyText(value);
    if (ok) {
      setCopiedTotpField(field);
    } else {
      setTotpNotice({ tone: 'error', text: 'Clipboard copy failed. Select and copy manually.' });
    }
  };

  const handleVerifyTOTP = async (evt: FormEvent) => {
    evt.preventDefault();
    const code = totpCode.trim();
    if (!/^\d{6}$/.test(code)) {
      setTotpNotice({ tone: 'error', text: 'Enter the 6-digit code from your authenticator app.' });
      return;
    }
    setTotpBusy(true);
    setTotpNotice(null);
    try {
      const res = await verifyTOTP(code);
      if (res.totp_enabled) {
        setTotpEnrollment(null);
        setTotpCode('');
        setCopiedTotpField(null);
        setTotpNotice({ tone: 'success', text: 'Two-factor authentication is now enabled.' });
        if (authStatus) {
          onAuthStatusChange({ ...authStatus, totp_enabled: true });
        }
        onAuthChanged?.();
      } else {
        setTotpNotice({ tone: 'error', text: 'Verification did not enable 2FA. Try again.' });
      }
    } catch (err) {
      setTotpNotice({ tone: 'error', text: `2FA verification failed: ${formatError(err)}` });
    } finally {
      setTotpBusy(false);
    }
  };

  const handleDisableTOTP = async (evt: FormEvent) => {
    evt.preventDefault();
    const code = totpDisableCode.trim();
    if (!/^\d{6}$/.test(code)) {
      setTotpNotice({ tone: 'error', text: 'Enter your current 6-digit authenticator code.' });
      return;
    }
    setTotpBusy(true);
    setTotpNotice(null);
    try {
      const res = await disableTOTP(code);
      if (!res.totp_enabled) {
        setTotpDisableCode('');
        setTotpNotice({ tone: 'success', text: 'Two-factor authentication has been disabled.' });
        if (authStatus) {
          onAuthStatusChange({ ...authStatus, totp_enabled: false });
        }
        onAuthChanged?.();
      } else {
        setTotpNotice({ tone: 'error', text: 'Could not disable 2FA. Check the code and try again.' });
      }
    } catch (err) {
      setTotpNotice({ tone: 'error', text: `Failed to disable 2FA: ${formatError(err)}` });
    } finally {
      setTotpBusy(false);
    }
  };

  const handleCreateUser = async (evt: FormEvent) => {
    evt.preventDefault();
    const username = newUsername.trim();
    if (!username) {
      setUsersNotice({ tone: 'error', text: 'Enter a username.' });
      return;
    }
    if (newUserPassword.length < 8) {
      setUsersNotice({ tone: 'error', text: 'Password must be at least 8 characters.' });
      return;
    }
    setCreatingUser(true);
    setUsersNotice(null);
    try {
      const created = await createUser({
        username,
        email: newEmail.trim() || undefined,
        password: newUserPassword,
        role: newUserRole,
      });
      setNewUsername('');
      setNewEmail('');
      setNewUserPassword('');
      setNewUserRole('user');
      setUsersNotice({ tone: 'success', text: `Created user "${created.username}" (${created.role}).` });
      await loadUsers();
    } catch (err) {
      setUsersNotice({ tone: 'error', text: `Failed to create user: ${formatError(err)}` });
    } finally {
      setCreatingUser(false);
    }
  };

  const handleToggleUserRole = async (user: UserRecord) => {
    const nextRole: UserRole = user.role === 'admin' ? 'user' : 'admin';
    setUpdatingUserId(user.id);
    setUsersNotice(null);
    try {
      await updateUser(user.id, { role: nextRole });
      setUsersNotice({ tone: 'success', text: `Updated "${user.username}" role to ${nextRole}.` });
      await loadUsers();
    } catch (err) {
      setUsersNotice({ tone: 'error', text: `Role update failed: ${formatError(err)}` });
    } finally {
      setUpdatingUserId(null);
    }
  };

  const handleToggleUserActive = async (user: UserRecord) => {
    const nextActive = !user.is_active;
    setUpdatingUserId(user.id);
    setUsersNotice(null);
    try {
      await updateUser(user.id, { is_active: nextActive });
      setUsersNotice({
        tone: 'success',
        text: `${nextActive ? 'Activated' : 'Disabled'} user "${user.username}".`,
      });
      await loadUsers();
    } catch (err) {
      setUsersNotice({ tone: 'error', text: `Status update failed: ${formatError(err)}` });
    } finally {
      setUpdatingUserId(null);
    }
  };

  const handleDeleteUser = async (user: UserRecord) => {
    setDeletingUserId(user.id);
    setUsersNotice(null);
    try {
      await deleteUser(user.id);
      setConfirmDeleteUserId(null);
      setUsersNotice({ tone: 'success', text: `Deleted user "${user.username}".` });
      await loadUsers();
    } catch (err) {
      setUsersNotice({ tone: 'error', text: `Delete user failed: ${formatError(err)}` });
    } finally {
      setDeletingUserId(null);
    }
  };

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

      {/* TOTP 2FA */}
      {showTOTP && (
        <section className="panel" aria-label="Two-factor authentication">
          <div className="panel-header">
            <div>
              <h2 className="panel-title">Two-Factor Authentication (TOTP)</h2>
              <p className="panel-subtitle">
                Protect your account login with a time-based 6-digit authenticator code.
              </p>
            </div>
            <span className={`chip mono ${totpEnabled ? 'ok' : 'warn'}`}>
              {totpEnabled ? '2FA Enabled' : '2FA Disabled'}
            </span>
          </div>

          <div className="panel-body security-section-stack">
            {totpNotice && (
              <div className={`notice-banner ${totpNotice.tone}`} role="status">
                <span>{totpNotice.text}</span>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={() => setTotpNotice(null)}
                >
                  Dismiss
                </button>
              </div>
            )}

            {!totpEnabled && !totpEnrollment && (
              <div>
                <button
                  type="button"
                  className="btn btn-primary"
                  disabled={totpBusy}
                  onClick={() => void handleEnrollTOTP()}
                >
                  {totpBusy ? 'Generating…' : 'Enroll TOTP 2FA'}
                </button>
              </div>
            )}

            {!totpEnabled && totpEnrollment && (
              <div className="secret-reveal-box" role="region" aria-label="TOTP enrollment">
                <div className="secret-reveal-head">
                  <strong>Add this secret to your authenticator app, then verify with a 6-digit code.</strong>
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    disabled={totpBusy}
                    onClick={() => {
                      setTotpEnrollment(null);
                      setTotpCode('');
                      setCopiedTotpField(null);
                    }}
                  >
                    Cancel
                  </button>
                </div>

                <div className="field">
                  <span className="field-label">Base32 Secret</span>
                  <div className="secret-reveal-row">
                    <code className="secret-plaintext mono">{totpEnrollment.secret}</code>
                    <button
                      type="button"
                      className="btn btn-sm"
                      onClick={() => void handleCopyTotpField('secret', totpEnrollment.secret)}
                    >
                      {copiedTotpField === 'secret' ? 'Copied!' : 'Copy'}
                    </button>
                  </div>
                </div>

                <div className="field">
                  <span className="field-label">otpauth:// URI</span>
                  <div className="secret-reveal-row">
                    <code className="secret-plaintext mono">{totpEnrollment.otpauth_uri}</code>
                    <button
                      type="button"
                      className="btn btn-sm"
                      onClick={() => void handleCopyTotpField('uri', totpEnrollment.otpauth_uri)}
                    >
                      {copiedTotpField === 'uri' ? 'Copied!' : 'Copy'}
                    </button>
                  </div>
                </div>

                <form className="totp-code-form" onSubmit={(evt) => void handleVerifyTOTP(evt)}>
                  <div className="field">
                    <label htmlFor="totp-verify-code">6-Digit Verification Code</label>
                    <input
                      id="totp-verify-code"
                      type="text"
                      inputMode="numeric"
                      pattern="[0-9]{6}"
                      maxLength={6}
                      autoComplete="one-time-code"
                      className="mono"
                      placeholder="123456"
                      value={totpCode}
                      onChange={(evt) => setTotpCode(evt.target.value)}
                      required
                    />
                  </div>
                  <button type="submit" className="btn btn-primary" disabled={totpBusy}>
                    {totpBusy ? 'Verifying…' : 'Verify & Enable 2FA'}
                  </button>
                </form>
              </div>
            )}

            {totpEnabled && (
              <div className="auth-setup-box">
                <div className="auth-setup-header">
                  <h3 className="subsection-title">Disable Two-Factor Authentication</h3>
                  <p className="panel-subtitle">
                    Enter your current 6-digit authenticator code to remove 2FA from your account.
                  </p>
                </div>
                <form className="totp-code-form" onSubmit={(evt) => void handleDisableTOTP(evt)}>
                  <div className="field">
                    <label htmlFor="totp-disable-code">6-Digit Authenticator Code</label>
                    <input
                      id="totp-disable-code"
                      type="text"
                      inputMode="numeric"
                      pattern="[0-9]{6}"
                      maxLength={6}
                      autoComplete="one-time-code"
                      className="mono"
                      placeholder="123456"
                      value={totpDisableCode}
                      onChange={(evt) => setTotpDisableCode(evt.target.value)}
                      required
                    />
                  </div>
                  <button type="submit" className="btn btn-danger" disabled={totpBusy}>
                    {totpBusy ? 'Disabling…' : 'Disable 2FA'}
                  </button>
                </form>
              </div>
            )}
          </div>
        </section>
      )}

      {/* Multi-User Management */}
      {isAdmin && (
        <section className="panel" aria-label="Multi-user management">
          <div className="panel-header">
            <div>
              <h2 className="panel-title">Multi-User Management</h2>
              <p className="panel-subtitle">
                Create, update roles, deactivate, or delete user accounts.
              </p>
            </div>
            <button
              type="button"
              className="btn btn-sm"
              disabled={loadingUsers}
              onClick={() => void loadUsers()}
            >
              Refresh
            </button>
          </div>

          <div className="panel-body security-section-stack">
            {usersNotice && (
              <div className={`notice-banner ${usersNotice.tone}`} role="status">
                <span>{usersNotice.text}</span>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={() => setUsersNotice(null)}
                >
                  Dismiss
                </button>
              </div>
            )}

            <div className="auth-setup-box">
              <h3 className="subsection-title">Create User</h3>
              <form className="form-grid" onSubmit={(evt) => void handleCreateUser(evt)}>
                <div className="field">
                  <label htmlFor="new-user-username">Username</label>
                  <input
                    id="new-user-username"
                    type="text"
                    placeholder="alice"
                    value={newUsername}
                    onChange={(evt) => setNewUsername(evt.target.value)}
                    required
                  />
                </div>
                <div className="field">
                  <label htmlFor="new-user-email">Email (optional)</label>
                  <input
                    id="new-user-email"
                    type="email"
                    placeholder="alice@example.com"
                    value={newEmail}
                    onChange={(evt) => setNewEmail(evt.target.value)}
                  />
                </div>
                <div className="field">
                  <label htmlFor="new-user-password">Password</label>
                  <input
                    id="new-user-password"
                    type="password"
                    autoComplete="new-password"
                    minLength={8}
                    placeholder="At least 8 characters"
                    value={newUserPassword}
                    onChange={(evt) => setNewUserPassword(evt.target.value)}
                    required
                  />
                </div>
                <div className="field">
                  <label htmlFor="new-user-role">Role</label>
                  <select
                    id="new-user-role"
                    value={newUserRole}
                    onChange={(evt) => setNewUserRole(evt.target.value as UserRole)}
                  >
                    <option value="user">user</option>
                    <option value="admin">admin</option>
                  </select>
                </div>
                <div>
                  <button type="submit" className="btn btn-primary" disabled={creatingUser}>
                    {creatingUser ? 'Creating…' : 'Create User'}
                  </button>
                </div>
              </form>
            </div>
          </div>

          <div className="table-wrap">
            {loadingUsers && users.length === 0 ? (
              <div className="panel-body">Loading users…</div>
            ) : users.length === 0 ? (
              <div className="panel-body">
                <p className="panel-subtitle">No users found.</p>
              </div>
            ) : (
              <table className="data-table">
                <thead>
                  <tr>
                    <th>Username</th>
                    <th>Email</th>
                    <th>Role</th>
                    <th>Status</th>
                    <th>2FA</th>
                    <th>Created</th>
                    <th>Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {users.map((user) => {
                    const isSelf = user.id === authStatus?.user?.id;
                    const isBusy = updatingUserId === user.id || deletingUserId === user.id;
                    const isConfirming = confirmDeleteUserId === user.id;
                    return (
                      <tr key={user.id}>
                        <td className="cell-primary">
                          <span>{user.username}</span>{' '}
                          {isSelf && <span className="chip mono">you</span>}
                        </td>
                        <td>{user.email || '—'}</td>
                        <td>
                          <span className={`chip mono ${user.role === 'admin' ? 'override' : ''}`}>
                            {user.role}
                          </span>
                        </td>
                        <td>
                          <span className={`chip mono ${user.is_active ? 'ok' : 'err'}`}>
                            {user.is_active ? 'Active' : 'Disabled'}
                          </span>
                        </td>
                        <td>
                          <span className={`chip mono ${user.totp_enabled ? 'ok' : ''}`}>
                            {user.totp_enabled ? 'Enabled' : 'Off'}
                          </span>
                        </td>
                        <td>
                          <time
                            dateTime={formatExactTime(user.created_at)}
                            title={formatExactTime(user.created_at)}
                          >
                            {formatRelativeTime(user.created_at)}
                          </time>
                        </td>
                        <td>
                          <div className="btn-group">
                            {isConfirming ? (
                              <>
                                <button
                                  type="button"
                                  className="btn btn-danger btn-sm"
                                  disabled={isBusy}
                                  onClick={() => void handleDeleteUser(user)}
                                >
                                  {deletingUserId === user.id ? 'Deleting…' : 'Confirm'}
                                </button>
                                <button
                                  type="button"
                                  className="btn btn-ghost btn-sm"
                                  disabled={isBusy}
                                  onClick={() => setConfirmDeleteUserId(null)}
                                >
                                  Cancel
                                </button>
                              </>
                            ) : (
                              <>
                                <button
                                  type="button"
                                  className="btn btn-ghost btn-sm"
                                  disabled={isBusy}
                                  onClick={() => void handleToggleUserRole(user)}
                                >
                                  Make {user.role === 'admin' ? 'user' : 'admin'}
                                </button>
                                <button
                                  type="button"
                                  className="btn btn-ghost btn-sm"
                                  disabled={isBusy}
                                  onClick={() => void handleToggleUserActive(user)}
                                >
                                  {user.is_active ? 'Disable' : 'Activate'}
                                </button>
                                <button
                                  type="button"
                                  className="btn btn-ghost btn-sm"
                                  disabled={isBusy}
                                  onClick={() => setConfirmDeleteUserId(user.id)}
                                >
                                  Delete
                                </button>
                              </>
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
      )}

      {/* Retention & Optional Extensions */}
      <section className="panel" aria-label="Retention and optional extensions">
        <div className="panel-header">
          <div>
            <h2 className="panel-title">Retention &amp; Optional Extensions</h2>
            <p className="panel-subtitle">
              Configure retention window, optional ML headline synthesis, and inspect sidecar status.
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

        <div className="panel-body security-section-stack">
          <div className="extensions-status-row" role="status" aria-label="Optional extension status">
            <span className={`chip mono ${health?.ml_enabled ? 'ok' : ''}`}>
              ML Sidecar: {health?.ml_enabled ? 'Enabled' : 'Disabled'}
            </span>
            {health?.ml_enabled && health.ml_embed_model && (
              <span className="chip mono">embed: {health.ml_embed_model}</span>
            )}
            {health?.ml_enabled && health.ml_chat_model && (
              <span className="chip mono">chat: {health.ml_chat_model}</span>
            )}
            <span className={`chip mono ${(health?.proxy_count ?? 0) > 0 ? 'ok' : ''}`}>
              Proxies: {health?.proxy_count ?? 0}
            </span>
            <span className={`chip mono ${health?.browser_sidecar_enabled ? 'ok' : ''}`}>
              Browser Sidecar: {health?.browser_sidecar_enabled ? 'Enabled' : 'Disabled'}
            </span>
          </div>

          {extensionNotice && (
            <div className={`notice-banner ${extensionNotice.tone}`} role="status">
              <span>{extensionNotice.text}</span>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setExtensionNotice(null)}
              >
                Dismiss
              </button>
            </div>
          )}

          <div className="extensions-controls-grid">
            <form
              className="auth-setup-box totp-code-form"
              onSubmit={(evt) => void handleSaveRetentionDays(evt)}
            >
              <div className="field">
                <label htmlFor="retention-days-input">Retention Days</label>
                <input
                  id="retention-days-input"
                  type="number"
                  min={1}
                  max={3650}
                  step={1}
                  placeholder="90"
                  value={retentionDaysDraft}
                  onChange={(evt) => setRetentionDaysDraft(evt.target.value)}
                  required
                />
              </div>
              <button
                type="submit"
                className="btn btn-primary"
                disabled={savingExtensionSettings}
              >
                {savingExtensionSettings ? 'Saving…' : 'Save Retention'}
              </button>
            </form>

            <div className="auth-setup-box extension-toggle-box">
              <label className="field-check extension-toggle-label">
                <input
                  type="checkbox"
                  checked={mlHeadlinesEnabled}
                  disabled={savingExtensionSettings}
                  onChange={(evt) => void handleToggleMLHeadlines(evt.target.checked)}
                />
                <span>ML Synthesized Headlines</span>
              </label>
              <span className="field-hint">
                {health?.ml_enabled
                  ? 'ML sidecar is connected. Use chat model to synthesize neutral cluster headlines.'
                  : 'ML sidecar is currently disabled in server configuration.'}
              </span>
            </div>
          </div>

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
      </section>
    </div>
  );
}
