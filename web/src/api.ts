export type LeanBucket =
  | 'left'
  | 'lean_left'
  | 'center'
  | 'lean_right'
  | 'right'
  | 'unknown';

export interface HealthResponse {
  status: string;
  schema_version: string;
  counts: {
    sources: number;
    feeds: number;
    articles: number;
    clusters: number;
    rating_packs: number;
  };
  ml_enabled?: boolean;
  ml_embed_model?: string;
  ml_chat_model?: string;
  proxy_count?: number;
  browser_sidecar_enabled?: boolean;
}

export interface SourceRecord {
  id: string;
  display_name: string;
  domain: string;
  homepage_url?: string | null;
  is_wire_service: boolean;
  lean: string;
  factuality?: number | null;
  ownership?: string | null;
  funding_type?: string | null;
  field_sources: Record<string, string>;
}

export interface SourceOverrideInput {
  lean?: string | null;
  factuality?: number | null;
  ownership?: string | null;
  funding_type?: string | null;
  is_wire_service?: boolean | null;
  notes?: string | null;
}

export interface FeedRecord {
  id: string;
  source_id: string;
  name: string;
  url: string;
  feed_type: string;
  category: string;
  poll_interval_seconds: number;
  enabled: boolean;
  etag?: string | null;
  last_modified?: string | null;
  last_checked_at?: number | string | null;
  last_success_at?: number | string | null;
  last_http_status?: number | null;
  consecutive_failures: number;
  next_poll_at: number | string;
  last_error?: string | null;
}

export interface CreateFeedInput {
  name: string;
  url: string;
  category: string;
  source_id?: string;
  poll_interval_seconds?: number;
}

export interface UpdateFeedInput {
  name?: string;
  category?: string;
  poll_interval_seconds?: number;
  enabled?: boolean;
}

export interface PollFeedResult {
  feed_id: string;
  http_status: number;
  not_modified: boolean;
  items_seen: number;
  items_inserted: number;
  error?: string | null;
}

export interface OPMLImportResult {
  imported: number;
  skipped: number;
  errors: string[];
}

export interface AdapterFeed {
  id: string;
  name: string;
  url: string;
  category: string;
  poll_interval: string | number;
}

export interface AdapterRecord {
  id: string;
  name: string;
  homepage: string;
  domains: string[];
  language: string;
  is_wire_service: boolean;
  auth: {
    mode: string;
  };
  feeds: AdapterFeed[];
}

export interface RatingPackRecord {
  id: string;
  name: string;
  version: string;
  license?: string | null;
  maintainer?: string | null;
  priority: number;
  enabled: boolean;
  source_file?: string | null;
  entry_count: number;
}

export interface UpdateRatingPackInput {
  enabled?: boolean;
  priority?: number;
}

export interface ArticleRecord {
  id: string;
  source_id: string;
  source_name: string;
  source_domain: string;
  feed_id?: string | null;
  category?: string | null;
  categories_json?: string;
  headline: string;
  lead_text: string;
  canonical_url: string;
  byline?: string | null;
  image_url?: string | null;
  published_at: number | string;
  is_wire_reprint: boolean;
  paywall_hint: boolean;
  is_read?: boolean;
  is_starred?: boolean;
}

export interface SpectrumPct {
  left: number;
  center: number;
  right: number;
}

export type BlindspotSide = 'left' | 'right';

export interface ClusterSummary {
  id: string;
  headline: string;
  headline_origin: string;
  headline_article_id: string;
  primary_category: string;
  entities: string[];
  keywords: string[];
  article_count: number;
  counted_source_count: number;
  wire_reprint_count: number;
  left_count: number;
  lean_left_count: number;
  center_count: number;
  lean_right_count: number;
  right_count: number;
  unknown_count: number;
  spectrum_pct: SpectrumPct;
  avg_factuality?: number | null;
  blindspot_side?: BlindspotSide | null;
  velocity_score: number;
  trending_score: number;
  first_published_at: number | string;
  last_published_at: number | string;
  top_sources: string[];
}

export interface EnrichedArticle {
  id: string;
  source_id: string;
  source_name: string;
  source_domain: string;
  headline: string;
  lead_text: string;
  canonical_url: string;
  byline?: string | null;
  image_url?: string | null;
  published_at: number | string;
  is_wire_reprint: boolean;
  wire_parent_article_id?: string | null;
  paywall_hint: boolean;
  lean: string;
  factuality?: number | null;
  ownership?: string | null;
  funding_type?: string | null;
  is_wire_service: boolean;
  is_read?: boolean;
  is_starred?: boolean;
}

export interface ClusterBuckets {
  left: EnrichedArticle[];
  lean_left: EnrichedArticle[];
  center: EnrichedArticle[];
  lean_right: EnrichedArticle[];
  right: EnrichedArticle[];
  unknown: EnrichedArticle[];
}

export interface ClusterDetail {
  cluster: ClusterSummary;
  articles: EnrichedArticle[];
  buckets: ClusterBuckets;
  wire_reprints: EnrichedArticle[];
}

export interface ClusterQuery {
  category?: string;
  blindspot?: string;
  lean?: string;
  min_factuality?: number;
  source_id?: string;
  window?: string;
  q?: string;
  sort?: string;
  limit?: number;
  offset?: number;
}

export interface MergeClustersInput {
  target_cluster_id: string;
  source_cluster_ids: string[];
}

export interface SplitClusterInput {
  article_ids: string[];
}

export interface SplitClusterResult {
  original: ClusterSummary;
  created: ClusterSummary;
}

export interface RecomputeClustersResult {
  clustered: number;
  recomputed: number;
}

export interface QuietHoursConfig {
  tz: string;
  start: string;
  end: string;
}

export interface DigestScheduleConfig {
  tz: string;
  morning: string;
  evening: string;
  channel_ids: string[];
  enabled: boolean;
}

export interface AppSettings {
  blindspot_min_sources: number;
  blindspot_low_pct: number;
  blindspot_high_pct: number;
  min_factuality: number;
  quiet_hours?: QuietHoursConfig | null;
  digest_schedule?: DigestScheduleConfig | null;
  ml_headlines_enabled?: boolean;
  retention_days?: number;
}

export type AuthMode = 'none' | 'session' | 'api_key' | 'proxy';

export interface AuthUser {
  id: string;
  username: string;
  role: string;
}

export interface AuthStatus {
  auth_required: boolean;
  authenticated: boolean;
  mode: AuthMode;
  user?: AuthUser;
  oidc_enabled?: boolean;
  totp_enabled?: boolean;
}

export interface TOTPEnrollResult {
  secret: string;
  otpauth_uri: string;
}

export interface TOTPStatusResult {
  totp_enabled: boolean;
}

export type UserRole = 'admin' | 'user';

export interface UserRecord {
  id: string;
  username: string;
  email?: string | null;
  role: UserRole;
  is_active: boolean;
  totp_enabled: boolean;
  created_at: number | string;
  updated_at: number | string;
}

export interface CreateUserInput {
  username: string;
  email?: string;
  password: string;
  role: UserRole;
}

export interface UpdateUserInput {
  role?: UserRole;
  is_active?: boolean;
  password?: string;
}

export interface AuthMe {
  id: string;
  username: string;
  role: string;
  mode: AuthMode;
}

export interface APIKeyRecord {
  id: string;
  name: string;
  key_prefix: string;
  scopes: string[];
  last_used_at?: number | string | null;
  expires_at?: number | string | null;
  created_at: number | string;
}

export interface CreatedAPIKey {
  id: string;
  name: string;
  key_prefix: string;
  plaintext: string;
  scopes: string[];
  created_at: number | string;
}

export type VaultScope = 'publisher' | 'gdrive' | 'smtp' | 'ml' | 'notify';

export interface VaultSecretMeta {
  id: string;
  scope: string;
  key_name: string;
  key_version: number;
  created_at: number | string;
  updated_at: number | string;
}

export interface ReaderView {
  article_id: string;
  title: string;
  byline?: string | null;
  published_at: number | string;
  canonical_url: string;
  clean_html: string;
  plain_text: string;
  used_auth_cookie: boolean;
  auth_expired: boolean;
  fallback_to_rss: boolean;
  is_read: boolean;
  is_starred: boolean;
}

export interface ArticleStateInput {
  is_read?: boolean;
  is_starred?: boolean;
}

export interface ArticleStateResponse {
  article_id: string;
  is_read: boolean;
  is_starred: boolean;
  read_at?: number | string | null;
  starred_at?: number | string | null;
}

export type ArchiveFormat = 'markdown' | 'pdf' | 'both';
export type ArchiveDownloadFormat = 'markdown' | 'pdf';

export interface ArchiveRecord {
  id: string;
  article_id: string;
  article_headline: string;
  source_name: string;
  format: ArchiveFormat | string;
  status: string;
  markdown_path?: string | null;
  pdf_path?: string | null;
  total_bytes: number;
  content_sha256?: string | null;
  error_message?: string | null;
  created_at: number | string;
  updated_at: number | string;
}

export interface RetentionRunResult {
  articles_deleted: number;
  clusters_deleted: number;
  sessions_deleted: number;
  jobs_deleted: number;
}

export type AlertChannelType =
  | 'rss'
  | 'ntfy'
  | 'webhook'
  | 'smtp'
  | 'shoutrrr'
  | 'apprise';

export interface AlertChannel {
  id: string;
  name: string;
  channel_type: AlertChannelType;
  config: Record<string, unknown>;
  secret_ref?: string | null;
  enabled: boolean;
  has_rss_token: boolean;
  created_at: number | string;
  updated_at: number | string;
  rss_token?: string;
  feed_url?: string;
}

export interface CreateAlertChannelInput {
  name: string;
  channel_type: AlertChannelType;
  config: Record<string, unknown>;
  secret_ref?: string | null;
  enabled?: boolean;
}

export interface UpdateAlertChannelInput {
  name?: string;
  config?: Record<string, unknown>;
  secret_ref?: string | null;
  enabled?: boolean;
}

export interface TestAlertChannelResult {
  status: 'sent' | 'failed';
  error?: string;
}

export type AlertMatchMode = 'any' | 'all';
export type AlertBlindspotSide = '' | 'left' | 'right';

export interface RuleCriteria {
  keywords: string[];
  exclude_keywords: string[];
  match_mode: AlertMatchMode;
  entities: string[];
  categories: string[];
  source_ids: string[];
  min_sources: number;
  min_velocity: number;
  blindspot_only: boolean;
  blindspot_side: AlertBlindspotSide;
}

export interface AlertRule {
  id: string;
  name: string;
  enabled: boolean;
  criteria: RuleCriteria;
  channel_ids: string[];
  auto_archive: boolean;
  auto_archive_format: ArchiveFormat;
  cooldown_seconds: number;
  last_triggered_at?: number | string | null;
  created_at: number | string;
  updated_at: number | string;
}

export interface CreateAlertRuleInput {
  name: string;
  enabled?: boolean;
  criteria: RuleCriteria;
  channel_ids: string[];
  auto_archive?: boolean;
  auto_archive_format?: ArchiveFormat;
  cooldown_seconds?: number;
}

export type UpdateAlertRuleInput = Partial<CreateAlertRuleInput>;

export type AlertDeliveryStatus = 'pending' | 'sent' | 'suppressed' | 'failed';

export interface AlertDelivery {
  id: string;
  rule_id?: string | null;
  rule_name?: string | null;
  channel_id?: string | null;
  channel_name?: string | null;
  cluster_id?: string | null;
  cluster_headline?: string | null;
  dedupe_key: string;
  status: AlertDeliveryStatus;
  error_message?: string | null;
  sent_at?: number | string | null;
  created_at: number | string;
}

export interface SendAlertDigestInput {
  channel_ids?: string[];
}

export interface SendAlertDigestResult {
  sent: number;
  failed: number;
  clusters_included: number;
}

export interface SSEEventPayload {
  event: string;
  data: unknown;
}

export type SSEStatus = 'connecting' | 'live' | 'offline';

export class APIError extends Error {
  readonly status: number;
  readonly data?: unknown;

  constructor(message: string, status: number, data?: unknown) {
    super(message);
    this.name = 'APIError';
    this.status = status;
    this.data = data;
  }
}

async function requestJSON<T>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers);
  if (init?.body !== undefined && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  headers.set('Accept', 'application/json');

  const response = await fetch(path, {
    credentials: 'same-origin',
    ...init,
    headers,
  });

  if (!response.ok) {
    let message = `Request failed (${response.status})`;
    let data: unknown;
    const text = await response.text();
    if (text) {
      try {
        const parsed = JSON.parse(text) as { error?: string; message?: string };
        data = parsed;
        if (parsed && typeof parsed === 'object' && typeof parsed.error === 'string' && parsed.error) {
          message = parsed.error;
        } else if (parsed && typeof parsed === 'object' && typeof parsed.message === 'string' && parsed.message) {
          message = parsed.message;
        } else {
          message = text;
        }
      } catch {
        message = text;
      }
    }
    throw new APIError(message, response.status, data);
  }

  if (response.status === 204) {
    return undefined as T;
  }

  return (await response.json()) as T;
}

export function getHealth(): Promise<HealthResponse> {
  return requestJSON<HealthResponse>('/api/v1/health');
}

export function listSources(): Promise<SourceRecord[]> {
  return requestJSON<SourceRecord[]>('/api/v1/sources');
}

export function putSourceOverride(
  sourceId: string,
  payload: SourceOverrideInput,
): Promise<SourceRecord> {
  return requestJSON<SourceRecord>(
    `/api/v1/sources/${encodeURIComponent(sourceId)}/override`,
    {
      method: 'PUT',
      body: JSON.stringify(payload),
    },
  );
}

export function deleteSourceOverride(sourceId: string): Promise<void> {
  return requestJSON<void>(
    `/api/v1/sources/${encodeURIComponent(sourceId)}/override`,
    {
      method: 'DELETE',
    },
  );
}

export function listFeeds(): Promise<FeedRecord[]> {
  return requestJSON<FeedRecord[]>('/api/v1/feeds');
}

export function createFeed(payload: CreateFeedInput): Promise<FeedRecord> {
  return requestJSON<FeedRecord>('/api/v1/feeds', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function updateFeed(
  feedId: string,
  payload: UpdateFeedInput,
): Promise<FeedRecord> {
  return requestJSON<FeedRecord>(
    `/api/v1/feeds/${encodeURIComponent(feedId)}`,
    {
      method: 'PATCH',
      body: JSON.stringify(payload),
    },
  );
}

export function deleteFeed(feedId: string): Promise<void> {
  return requestJSON<void>(`/api/v1/feeds/${encodeURIComponent(feedId)}`, {
    method: 'DELETE',
  });
}

export function pollFeed(feedId: string): Promise<PollFeedResult> {
  return requestJSON<PollFeedResult>(
    `/api/v1/feeds/${encodeURIComponent(feedId)}/poll`,
    {
      method: 'POST',
    },
  );
}

export function importOPML(xmlText: string): Promise<OPMLImportResult> {
  return requestJSON<OPMLImportResult>('/api/v1/feeds/opml/import', {
    method: 'POST',
    headers: {
      'Content-Type': 'text/xml',
    },
    body: xmlText,
  });
}

export function getOPMLExportURL(): string {
  return '/api/v1/feeds/opml/export';
}

export function listAdapters(): Promise<AdapterRecord[]> {
  return requestJSON<AdapterRecord[]>('/api/v1/adapters');
}

export function listRatingPacks(): Promise<RatingPackRecord[]> {
  return requestJSON<RatingPackRecord[]>('/api/v1/rating-packs');
}

export function updateRatingPack(
  packId: string,
  payload: UpdateRatingPackInput,
): Promise<RatingPackRecord> {
  return requestJSON<RatingPackRecord>(
    `/api/v1/rating-packs/${encodeURIComponent(packId)}`,
    {
      method: 'PATCH',
      body: JSON.stringify(payload),
    },
  );
}

export function deleteRatingPack(packId: string): Promise<void> {
  return requestJSON<void>(
    `/api/v1/rating-packs/${encodeURIComponent(packId)}`,
    {
      method: 'DELETE',
    },
  );
}

export function listArticles(
  query: string,
  limit = 100,
): Promise<ArticleRecord[]> {
  const params = new URLSearchParams();
  if (query.trim()) {
    params.set('q', query.trim());
  }
  params.set('limit', String(limit));
  return requestJSON<ArticleRecord[]>(`/api/v1/articles?${params.toString()}`);
}

export function listClusters(
  query: ClusterQuery = {},
): Promise<ClusterSummary[]> {
  const params = new URLSearchParams();
  if (query.category && query.category.trim() && query.category.toLowerCase() !== 'all') {
    params.set('category', query.category.trim().toLowerCase());
  }
  if (query.blindspot && query.blindspot.trim()) {
    params.set('blindspot', query.blindspot.trim());
  }
  if (query.lean && query.lean.trim()) {
    params.set('lean', query.lean.trim());
  }
  if (
    query.min_factuality !== undefined &&
    Number.isFinite(query.min_factuality) &&
    query.min_factuality > 0
  ) {
    params.set('min_factuality', String(query.min_factuality));
  }
  if (query.source_id && query.source_id.trim()) {
    params.set('source_id', query.source_id.trim());
  }
  if (query.window && query.window.trim() && query.window.trim() !== 'all') {
    params.set('window', query.window.trim());
  }
  if (query.q && query.q.trim()) {
    params.set('q', query.q.trim());
  }
  if (query.sort && query.sort.trim()) {
    params.set('sort', query.sort.trim());
  }
  if (query.limit !== undefined && Number.isFinite(query.limit)) {
    params.set('limit', String(query.limit));
  }
  if (query.offset !== undefined && Number.isFinite(query.offset) && query.offset > 0) {
    params.set('offset', String(query.offset));
  }
  const qs = params.toString();
  return requestJSON<ClusterSummary[]>(`/api/v1/clusters${qs ? `?${qs}` : ''}`);
}

export function getCluster(clusterId: string): Promise<ClusterDetail> {
  return requestJSON<ClusterDetail>(
    `/api/v1/clusters/${encodeURIComponent(clusterId)}`,
  );
}

export function mergeClusters(
  payload: MergeClustersInput,
): Promise<ClusterSummary> {
  return requestJSON<ClusterSummary>('/api/v1/clusters/merge', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function splitCluster(
  clusterId: string,
  payload: SplitClusterInput,
): Promise<SplitClusterResult> {
  return requestJSON<SplitClusterResult>(
    `/api/v1/clusters/${encodeURIComponent(clusterId)}/split`,
    {
      method: 'POST',
      body: JSON.stringify(payload),
    },
  );
}

export function recomputeClusters(): Promise<RecomputeClustersResult> {
  return requestJSON<RecomputeClustersResult>('/api/v1/clusters/recompute', {
    method: 'POST',
  });
}

export function getSettings(): Promise<AppSettings> {
  return requestJSON<AppSettings>('/api/v1/settings');
}

export function updateSettings(
  payload: Partial<AppSettings>,
): Promise<AppSettings> {
  return requestJSON<AppSettings>('/api/v1/settings', {
    method: 'PATCH',
    body: JSON.stringify(payload),
  });
}

// Auth & API Keys

export function getAuthStatus(): Promise<AuthStatus> {
  return requestJSON<AuthStatus>('/api/v1/auth/status');
}

export function setupAuth(password: string): Promise<AuthStatus> {
  return requestJSON<AuthStatus>('/api/v1/auth/setup', {
    method: 'POST',
    body: JSON.stringify({ password }),
  });
}

export function loginAuth(
  username: string,
  password: string,
  totpCode?: string,
): Promise<AuthStatus> {
  const payload: { username: string; password: string; totp_code?: string } = {
    username,
    password,
  };
  if (totpCode && totpCode.trim()) {
    payload.totp_code = totpCode.trim();
  }
  return requestJSON<AuthStatus>('/api/v1/auth/login', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function enrollTOTP(): Promise<TOTPEnrollResult> {
  return requestJSON<TOTPEnrollResult>('/api/v1/auth/2fa/enroll', {
    method: 'POST',
  });
}

export function verifyTOTP(code: string): Promise<TOTPStatusResult> {
  return requestJSON<TOTPStatusResult>('/api/v1/auth/2fa/verify', {
    method: 'POST',
    body: JSON.stringify({ code }),
  });
}

export function disableTOTP(code: string): Promise<TOTPStatusResult> {
  return requestJSON<TOTPStatusResult>('/api/v1/auth/2fa/disable', {
    method: 'POST',
    body: JSON.stringify({ code }),
  });
}

export function listUsers(): Promise<UserRecord[]> {
  return requestJSON<UserRecord[]>('/api/v1/users');
}

export function createUser(payload: CreateUserInput): Promise<UserRecord> {
  return requestJSON<UserRecord>('/api/v1/users', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function updateUser(
  id: string,
  payload: UpdateUserInput,
): Promise<UserRecord> {
  return requestJSON<UserRecord>(`/api/v1/users/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(payload),
  });
}

export function deleteUser(id: string): Promise<void> {
  return requestJSON<void>(`/api/v1/users/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}

export function logoutAuth(): Promise<void> {
  return requestJSON<void>('/api/v1/auth/logout', {
    method: 'POST',
  });
}

export function getAuthMe(): Promise<AuthMe> {
  return requestJSON<AuthMe>('/api/v1/auth/me');
}

export function listAPIKeys(): Promise<APIKeyRecord[]> {
  return requestJSON<APIKeyRecord[]>('/api/v1/auth/api-keys');
}

export function createAPIKey(
  name: string,
  scopes: string[],
): Promise<CreatedAPIKey> {
  return requestJSON<CreatedAPIKey>('/api/v1/auth/api-keys', {
    method: 'POST',
    body: JSON.stringify({ name, scopes }),
  });
}

export function deleteAPIKey(id: string): Promise<void> {
  return requestJSON<void>(`/api/v1/auth/api-keys/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}

// Encrypted Credential Vault

export function listVaultSecrets(): Promise<VaultSecretMeta[]> {
  return requestJSON<VaultSecretMeta[]>('/api/v1/vault');
}

export function putVaultSecret(
  scope: string,
  keyName: string,
  value: string,
): Promise<VaultSecretMeta> {
  return requestJSON<VaultSecretMeta>(
    `/api/v1/vault/${encodeURIComponent(scope)}/${encodeURIComponent(keyName)}`,
    {
      method: 'PUT',
      body: JSON.stringify({ value }),
    },
  );
}

export function deleteVaultSecret(scope: string, keyName: string): Promise<void> {
  return requestJSON<void>(
    `/api/v1/vault/${encodeURIComponent(scope)}/${encodeURIComponent(keyName)}`,
    {
      method: 'DELETE',
    },
  );
}

// Reader & Article State

export function getArticleReader(articleId: string): Promise<ReaderView> {
  return requestJSON<ReaderView>(
    `/api/v1/articles/${encodeURIComponent(articleId)}/reader`,
  );
}

export function updateArticleState(
  articleId: string,
  payload: ArticleStateInput,
): Promise<ArticleStateResponse> {
  return requestJSON<ArticleStateResponse>(
    `/api/v1/articles/${encodeURIComponent(articleId)}/state`,
    {
      method: 'POST',
      body: JSON.stringify(payload),
    },
  );
}

// Archives

export function listArchives(): Promise<ArchiveRecord[]> {
  return requestJSON<ArchiveRecord[]>('/api/v1/archives');
}

export function createArchive(
  articleId: string,
  format: ArchiveFormat,
): Promise<ArchiveRecord> {
  return requestJSON<ArchiveRecord>('/api/v1/archives', {
    method: 'POST',
    body: JSON.stringify({ article_id: articleId, format }),
  });
}

export function getArchiveDownloadURL(
  id: string,
  format: ArchiveDownloadFormat,
): string {
  return `/api/v1/archives/${encodeURIComponent(id)}/download/${format}`;
}

export function deleteArchive(id: string): Promise<void> {
  return requestJSON<void>(`/api/v1/archives/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}

// Retention

export function runRetentionPrune(): Promise<RetentionRunResult> {
  return requestJSON<RetentionRunResult>('/api/v1/retention/run', {
    method: 'POST',
  });
}

// Alerts & Notifications

export function listAlertChannels(): Promise<AlertChannel[]> {
  return requestJSON<AlertChannel[]>('/api/v1/alerts/channels');
}

export function createAlertChannel(
  payload: CreateAlertChannelInput,
): Promise<AlertChannel> {
  return requestJSON<AlertChannel>('/api/v1/alerts/channels', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function updateAlertChannel(
  id: string,
  payload: UpdateAlertChannelInput,
): Promise<AlertChannel> {
  return requestJSON<AlertChannel>(
    `/api/v1/alerts/channels/${encodeURIComponent(id)}`,
    {
      method: 'PATCH',
      body: JSON.stringify(payload),
    },
  );
}

export function deleteAlertChannel(id: string): Promise<void> {
  return requestJSON<void>(
    `/api/v1/alerts/channels/${encodeURIComponent(id)}`,
    {
      method: 'DELETE',
    },
  );
}

export function testAlertChannel(id: string): Promise<TestAlertChannelResult> {
  return requestJSON<TestAlertChannelResult>(
    `/api/v1/alerts/channels/${encodeURIComponent(id)}/test`,
    {
      method: 'POST',
    },
  );
}

export function listAlertRules(): Promise<AlertRule[]> {
  return requestJSON<AlertRule[]>('/api/v1/alerts/rules');
}

export function createAlertRule(
  payload: CreateAlertRuleInput,
): Promise<AlertRule> {
  return requestJSON<AlertRule>('/api/v1/alerts/rules', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function updateAlertRule(
  id: string,
  payload: UpdateAlertRuleInput,
): Promise<AlertRule> {
  return requestJSON<AlertRule>(
    `/api/v1/alerts/rules/${encodeURIComponent(id)}`,
    {
      method: 'PATCH',
      body: JSON.stringify(payload),
    },
  );
}

export function deleteAlertRule(id: string): Promise<void> {
  return requestJSON<void>(`/api/v1/alerts/rules/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}

export function listAlertDeliveries(limit = 50): Promise<AlertDelivery[]> {
  const params = new URLSearchParams({ limit: String(limit) });
  return requestJSON<AlertDelivery[]>(
    `/api/v1/alerts/deliveries?${params.toString()}`,
  );
}

export function sendAlertDigest(
  payload: SendAlertDigestInput = {},
): Promise<SendAlertDigestResult> {
  return requestJSON<SendAlertDigestResult>('/api/v1/alerts/digest/send', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

const KNOWN_SSE_EVENTS = [
  'feed.polled',
  'cluster.updated',
  'archive.completed',
  'alert.fired',
  'source.updated',
  'pack.updated',
] as const;

export interface SubscribeSSEOptions {
  onStatus: (status: SSEStatus) => void;
  onEvent: (payload: SSEEventPayload) => void;
}

export function subscribeEvents({
  onStatus,
  onEvent,
}: SubscribeSSEOptions): () => void {
  onStatus('connecting');
  const source = new EventSource('/api/v1/events');

  const dispatch = (eventName: string, raw: MessageEvent<string>) => {
    let parsed: unknown = raw.data;
    if (typeof raw.data === 'string' && raw.data.length > 0) {
      try {
        parsed = JSON.parse(raw.data) as unknown;
      } catch {
        parsed = raw.data;
      }
    }
    onEvent({ event: eventName, data: parsed });
  };

  const listeners = KNOWN_SSE_EVENTS.map((name) => {
    const handler = (evt: Event) => {
      dispatch(name, evt as MessageEvent<string>);
    };
    source.addEventListener(name, handler);
    return { name, handler };
  });

  source.onopen = () => {
    onStatus('live');
  };

  source.onmessage = (evt: MessageEvent<string>) => {
    dispatch('message', evt);
  };

  source.onerror = () => {
    onStatus(source.readyState === EventSource.CONNECTING ? 'connecting' : 'offline');
  };

  return () => {
    for (const { name, handler } of listeners) {
      source.removeEventListener(name, handler);
    }
    source.close();
  };
}
