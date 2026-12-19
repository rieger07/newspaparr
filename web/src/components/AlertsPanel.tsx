import { useCallback, useEffect, useMemo, useState } from 'react';
import type { FormEvent } from 'react';
import {
  createAlertChannel,
  createAlertRule,
  deleteAlertChannel,
  deleteAlertRule,
  listAlertChannels,
  listAlertDeliveries,
  listAlertRules,
  sendAlertDigest,
  testAlertChannel,
  updateAlertChannel,
  updateAlertRule,
  updateSettings,
} from '../api';
import type {
  AlertBlindspotSide,
  AlertChannel,
  AlertChannelType,
  AlertDelivery,
  AlertDeliveryStatus,
  AlertMatchMode,
  AlertRule,
  AppSettings,
  ArchiveFormat,
} from '../api';
import {
  asArray,
  formatError,
  formatExactTime,
  formatRelativeTime,
} from '../utils';

interface AlertsPanelProps {
  settings: AppSettings | null;
  deliveriesRefreshKey: number;
  onSettingsChange: (next: AppSettings) => void;
  onDeliveriesCountChange?: (count: number) => void;
  onRulesCountChange?: (count: number) => void;
  onUnauthorized?: (err: unknown) => boolean;
}

interface FeedbackState {
  tone: 'success' | 'error' | 'info';
  text: string;
}

interface RSSRevealState {
  channelName: string;
  feedUrl?: string;
  rssToken?: string;
}

const CHANNEL_TYPE_OPTIONS: { value: AlertChannelType; label: string }[] = [
  { value: 'rss', label: 'RSS Feed' },
  { value: 'ntfy', label: 'ntfy' },
  { value: 'webhook', label: 'Webhook (HTTP POST)' },
  { value: 'smtp', label: 'SMTP Email' },
  { value: 'shoutrrr', label: 'Shoutrrr' },
  { value: 'apprise', label: 'Apprise' },
];

const ARCHIVE_FORMAT_OPTIONS: { value: ArchiveFormat; label: string }[] = [
  { value: 'markdown', label: 'Markdown' },
  { value: 'pdf', label: 'PDF' },
  { value: 'both', label: 'MD + PDF' },
];

const DELIVERY_LIMIT = 50;

function getBrowserTZ(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  } catch {
    return 'UTC';
  }
}

function parseCSV(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(',')) {
    const trimmed = part.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
  }
  return out;
}

function parseMultiValue(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(/[,\n]+/)) {
    const trimmed = part.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
  }
  return out;
}

function formatChannelTypeLabel(type: AlertChannelType): string {
  switch (type) {
    case 'rss':
      return 'RSS';
    case 'ntfy':
      return 'ntfy';
    case 'webhook':
      return 'Webhook';
    case 'smtp':
      return 'SMTP';
    case 'shoutrrr':
      return 'Shoutrrr';
    case 'apprise':
      return 'Apprise';
    default:
      return type;
  }
}

function getChannelConfigSummary(channel: AlertChannel): string {
  const cfg = channel.config ?? {};
  const str = (key: string): string => {
    const val = cfg[key];
    return typeof val === 'string' && val.trim() ? val.trim() : '';
  };

  switch (channel.channel_type) {
    case 'rss':
      return channel.has_rss_token ? 'Token-protected alert feed' : 'RSS alert feed';
    case 'ntfy': {
      const url = str('url') || 'https://ntfy.sh';
      const topic = str('topic');
      return topic ? `${url.replace(/\/$/, '')}/${topic}` : url;
    }
    case 'webhook':
      return str('url') || 'No URL configured';
    case 'smtp': {
      const host = str('host');
      const port = cfg.port !== undefined ? `:${String(cfg.port)}` : '';
      const to = Array.isArray(cfg.to)
        ? cfg.to.filter((item): item is string => typeof item === 'string').join(', ')
        : str('to');
      if (host && to) return `${host}${port} → ${to}`;
      if (host) return `${host}${port}`;
      return to || 'SMTP relay';
    }
    case 'shoutrrr':
      return str('shoutrrr_url') || str('url') || 'Shoutrrr target';
    case 'apprise': {
      const endpoint = str('apprise_url') || str('url');
      const urls = Array.isArray(cfg.urls)
        ? cfg.urls.filter((item): item is string => typeof item === 'string').length
        : 0;
      if (endpoint && urls > 0) return `${endpoint} (${urls} target${urls === 1 ? '' : 's'})`;
      if (endpoint) return endpoint;
      if (urls > 0) return `${urls} Apprise URL${urls === 1 ? '' : 's'}`;
      return 'Apprise target';
    }
    default:
      return 'Configured';
  }
}

function getDeliveryStatusTone(status: AlertDeliveryStatus): string {
  switch (status) {
    case 'sent':
      return 'ok';
    case 'failed':
      return 'err';
    case 'suppressed':
      return 'warn';
    case 'pending':
      return 'wire';
    default:
      return '';
  }
}

function formatCooldown(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return 'None';
  if (seconds % 3600 === 0) return `${seconds / 3600}h`;
  if (seconds % 60 === 0) return `${seconds / 60}m`;
  return `${seconds}s`;
}

export default function AlertsPanel({
  settings,
  deliveriesRefreshKey,
  onSettingsChange,
  onDeliveriesCountChange,
  onRulesCountChange,
  onUnauthorized,
}: AlertsPanelProps) {
  const [channels, setChannels] = useState<AlertChannel[]>([]);
  const [rules, setRules] = useState<AlertRule[]>([]);
  const [deliveries, setDeliveries] = useState<AlertDelivery[]>([]);
  const [loadingChannels, setLoadingChannels] = useState(true);
  const [loadingRules, setLoadingRules] = useState(true);
  const [loadingDeliveries, setLoadingDeliveries] = useState(true);

  const [channelFeedback, setChannelFeedback] = useState<FeedbackState | null>(null);
  const [ruleFeedback, setRuleFeedback] = useState<FeedbackState | null>(null);
  const [scheduleFeedback, setScheduleFeedback] = useState<FeedbackState | null>(null);
  const [deliveryFeedback, setDeliveryFeedback] = useState<FeedbackState | null>(null);

  // Create channel form state
  const [chName, setChName] = useState('');
  const [chType, setChType] = useState<AlertChannelType>('ntfy');
  const [chSecretRef, setChSecretRef] = useState('');
  const [chEnabled, setChEnabled] = useState(true);
  const [chURL, setChURL] = useState('https://ntfy.sh');
  const [chTopic, setChTopic] = useState('');
  const [chPriority, setChPriority] = useState('');
  const [chHost, setChHost] = useState('');
  const [chPort, setChPort] = useState('587');
  const [chUsername, setChUsername] = useState('');
  const [chFrom, setChFrom] = useState('');
  const [chTo, setChTo] = useState('');
  const [chShoutrrrURL, setChShoutrrrURL] = useState('');
  const [chAppriseURL, setChAppriseURL] = useState('');
  const [chAppriseURLs, setChAppriseURLs] = useState('');
  const [creatingChannel, setCreatingChannel] = useState(false);

  // One-time RSS reveal box
  const [rssReveal, setRssReveal] = useState<RSSRevealState | null>(null);
  const [copiedField, setCopiedField] = useState<string | null>(null);

  // Per-channel row state
  const [channelBusyIds, setChannelBusyIds] = useState<Record<string, boolean>>({});
  const [testingChannelIds, setTestingChannelIds] = useState<Record<string, boolean>>({});
  const [confirmDeleteChannelId, setConfirmDeleteChannelId] = useState<string | null>(null);

  // Create rule form state
  const [ruleName, setRuleName] = useState('');
  const [ruleKeywords, setRuleKeywords] = useState('');
  const [ruleExcludeKeywords, setRuleExcludeKeywords] = useState('');
  const [ruleMatchMode, setRuleMatchMode] = useState<AlertMatchMode>('any');
  const [ruleEntities, setRuleEntities] = useState('');
  const [ruleCategories, setRuleCategories] = useState('');
  const [ruleMinSources, setRuleMinSources] = useState('0');
  const [ruleMinVelocity, setRuleMinVelocity] = useState('0');
  const [ruleBlindspotOnly, setRuleBlindspotOnly] = useState(false);
  const [ruleBlindspotSide, setRuleBlindspotSide] = useState<AlertBlindspotSide>('');
  const [ruleCooldown, setRuleCooldown] = useState('3600');
  const [ruleAutoArchive, setRuleAutoArchive] = useState(false);
  const [ruleArchiveFormat, setRuleArchiveFormat] = useState<ArchiveFormat>('markdown');
  const [ruleEnabled, setRuleEnabled] = useState(true);
  const [ruleChannelIds, setRuleChannelIds] = useState<string[]>([]);
  const [creatingRule, setCreatingRule] = useState(false);

  // Per-rule row state
  const [ruleBusyIds, setRuleBusyIds] = useState<Record<string, boolean>>({});
  const [confirmDeleteRuleId, setConfirmDeleteRuleId] = useState<string | null>(null);

  // Quiet hours state
  const [quietTZ, setQuietTZ] = useState(getBrowserTZ());
  const [quietStart, setQuietStart] = useState('22:00');
  const [quietEnd, setQuietEnd] = useState('07:00');
  const [savingQuiet, setSavingQuiet] = useState(false);

  // Digest schedule state
  const [digestEnabled, setDigestEnabled] = useState(false);
  const [digestTZ, setDigestTZ] = useState(getBrowserTZ());
  const [digestMorning, setDigestMorning] = useState('07:30');
  const [digestEvening, setDigestEvening] = useState('19:00');
  const [digestChannelIds, setDigestChannelIds] = useState<string[]>([]);
  const [savingDigest, setSavingDigest] = useState(false);
  const [sendingDigest, setSendingDigest] = useState(false);

  const channelById = useMemo(() => {
    const map = new Map<string, AlertChannel>();
    for (const ch of channels) {
      map.set(ch.id, ch);
    }
    return map;
  }, [channels]);

  const fetchChannels = useCallback(async () => {
    setLoadingChannels(true);
    try {
      const items = await listAlertChannels();
      setChannels(asArray(items));
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setChannelFeedback({ tone: 'error', text: `Failed to load channels: ${formatError(err)}` });
    } finally {
      setLoadingChannels(false);
    }
  }, [onUnauthorized]);

  const fetchRules = useCallback(async () => {
    setLoadingRules(true);
    try {
      const items = await listAlertRules();
      const arr = asArray(items);
      setRules(arr);
      onRulesCountChange?.(arr.length);
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setRuleFeedback({ tone: 'error', text: `Failed to load rules: ${formatError(err)}` });
    } finally {
      setLoadingRules(false);
    }
  }, [onRulesCountChange, onUnauthorized]);

  const fetchDeliveries = useCallback(async () => {
    setLoadingDeliveries(true);
    try {
      const items = await listAlertDeliveries(DELIVERY_LIMIT);
      const arr = asArray(items);
      setDeliveries(arr);
      onDeliveriesCountChange?.(arr.length);
      setDeliveryFeedback(null);
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setDeliveryFeedback({ tone: 'error', text: `Failed to load deliveries: ${formatError(err)}` });
    } finally {
      setLoadingDeliveries(false);
    }
  }, [onDeliveriesCountChange, onUnauthorized]);

  useEffect(() => {
    void fetchChannels();
    void fetchRules();
    void fetchDeliveries();
  }, [fetchChannels, fetchDeliveries, fetchRules]);

  useEffect(() => {
    if (deliveriesRefreshKey === 0) return;
    void fetchDeliveries();
    void fetchRules();
  }, [deliveriesRefreshKey, fetchDeliveries, fetchRules]);

  useEffect(() => {
    if (settings?.quiet_hours) {
      setQuietTZ(settings.quiet_hours.tz || getBrowserTZ());
      setQuietStart(settings.quiet_hours.start || '22:00');
      setQuietEnd(settings.quiet_hours.end || '07:00');
    }
  }, [settings?.quiet_hours]);

  useEffect(() => {
    if (settings?.digest_schedule) {
      setDigestEnabled(Boolean(settings.digest_schedule.enabled));
      setDigestTZ(settings.digest_schedule.tz || getBrowserTZ());
      setDigestMorning(settings.digest_schedule.morning || '07:30');
      setDigestEvening(settings.digest_schedule.evening || '19:00');
      setDigestChannelIds(asArray(settings.digest_schedule.channel_ids));
    }
  }, [settings?.digest_schedule]);

  const handleChannelTypeChange = (nextType: AlertChannelType) => {
    setChType(nextType);
    if (nextType === 'ntfy' && !chURL.trim()) {
      setChURL('https://ntfy.sh');
    } else if (nextType === 'webhook' && chURL.trim() === 'https://ntfy.sh') {
      setChURL('');
    }
  };

  const handleCopy = async (label: string, value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      setCopiedField(label);
      window.setTimeout(() => {
        setCopiedField((prev) => (prev === label ? null : prev));
      }, 1800);
    } catch {
      setChannelFeedback({ tone: 'error', text: 'Copy failed. Select and copy the value manually.' });
    }
  };

  const buildChannelConfig = (): { config: Record<string, unknown>; error?: string } => {
    switch (chType) {
      case 'rss':
        return { config: {} };
      case 'ntfy': {
        if (!chTopic.trim()) {
          return { config: {}, error: 'Enter an ntfy topic.' };
        }
        const config: Record<string, unknown> = {
          url: chURL.trim() || 'https://ntfy.sh',
          topic: chTopic.trim(),
        };
        if (chPriority.trim()) {
          config.priority = chPriority.trim();
        }
        return { config };
      }
      case 'webhook': {
        if (!chURL.trim()) {
          return { config: {}, error: 'Enter a webhook URL.' };
        }
        return { config: { url: chURL.trim() } };
      }
      case 'smtp': {
        if (!chHost.trim() || !chFrom.trim() || !chTo.trim()) {
          return { config: {}, error: 'Enter SMTP host, from address, and recipient(s).' };
        }
        const portNum = Number(chPort);
        if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
          return { config: {}, error: 'SMTP port must be between 1 and 65535.' };
        }
        const config: Record<string, unknown> = {
          host: chHost.trim(),
          port: portNum,
          from: chFrom.trim(),
          to: chTo.trim(),
        };
        if (chUsername.trim()) {
          config.username = chUsername.trim();
        }
        return { config };
      }
      case 'shoutrrr': {
        if (!chShoutrrrURL.trim()) {
          return { config: {}, error: 'Enter a Shoutrrr URL.' };
        }
        return { config: { shoutrrr_url: chShoutrrrURL.trim() } };
      }
      case 'apprise': {
        const urls = parseMultiValue(chAppriseURLs);
        const endpoint = chAppriseURL.trim();
        if (!endpoint && urls.length === 0) {
          return { config: {}, error: 'Enter an Apprise API URL or at least one target URL.' };
        }
        const config: Record<string, unknown> = {};
        if (endpoint) config.apprise_url = endpoint;
        if (urls.length > 0) config.urls = urls;
        return { config };
      }
      default:
        return { config: {} };
    }
  };

  const resetChannelForm = () => {
    setChName('');
    setChSecretRef('');
    setChEnabled(true);
    setChURL(chType === 'ntfy' ? 'https://ntfy.sh' : '');
    setChTopic('');
    setChPriority('');
    setChHost('');
    setChPort('587');
    setChUsername('');
    setChFrom('');
    setChTo('');
    setChShoutrrrURL('');
    setChAppriseURL('');
    setChAppriseURLs('');
  };

  const handleCreateChannel = async (evt: FormEvent) => {
    evt.preventDefault();
    if (!chName.trim()) {
      setChannelFeedback({ tone: 'error', text: 'Enter a channel name.' });
      return;
    }
    const { config, error } = buildChannelConfig();
    if (error) {
      setChannelFeedback({ tone: 'error', text: error });
      return;
    }
    setCreatingChannel(true);
    setChannelFeedback(null);
    try {
      const created = await createAlertChannel({
        name: chName.trim(),
        channel_type: chType,
        config,
        secret_ref: chSecretRef.trim() || null,
        enabled: chEnabled,
      });
      setChannels((prev) => [...prev, created]);
      if (created.channel_type === 'rss' && (created.feed_url || created.rss_token)) {
        setRssReveal({
          channelName: created.name,
          feedUrl: created.feed_url,
          rssToken: created.rss_token,
        });
      }
      resetChannelForm();
      setChannelFeedback({
        tone: 'success',
        text: `Created ${formatChannelTypeLabel(created.channel_type)} channel "${created.name}".`,
      });
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setChannelFeedback({ tone: 'error', text: `Create channel failed: ${formatError(err)}` });
    } finally {
      setCreatingChannel(false);
    }
  };

  const handleToggleChannel = async (channel: AlertChannel) => {
    setChannelBusyIds((prev) => ({ ...prev, [channel.id]: true }));
    setChannelFeedback(null);
    try {
      const updated = await updateAlertChannel(channel.id, { enabled: !channel.enabled });
      setChannels((prev) => prev.map((item) => (item.id === updated.id ? updated : item)));
      setChannelFeedback({
        tone: 'success',
        text: `${updated.enabled ? 'Enabled' : 'Disabled'} channel "${updated.name}".`,
      });
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setChannelFeedback({ tone: 'error', text: `Update failed: ${formatError(err)}` });
    } finally {
      setChannelBusyIds((prev) => ({ ...prev, [channel.id]: false }));
    }
  };

  const handleTestChannel = async (channel: AlertChannel) => {
    setTestingChannelIds((prev) => ({ ...prev, [channel.id]: true }));
    setChannelFeedback(null);
    try {
      const result = await testAlertChannel(channel.id);
      if (result.status === 'sent') {
        setChannelFeedback({ tone: 'success', text: `Test sent via "${channel.name}".` });
      } else {
        setChannelFeedback({
          tone: 'error',
          text: `Test failed for "${channel.name}": ${result.error || 'Delivery rejected.'}`,
        });
      }
      void fetchDeliveries();
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setChannelFeedback({ tone: 'error', text: `Test failed: ${formatError(err)}` });
    } finally {
      setTestingChannelIds((prev) => ({ ...prev, [channel.id]: false }));
    }
  };

  const handleDeleteChannel = async (channel: AlertChannel) => {
    setChannelBusyIds((prev) => ({ ...prev, [channel.id]: true }));
    setChannelFeedback(null);
    try {
      await deleteAlertChannel(channel.id);
      setConfirmDeleteChannelId(null);
      setChannels((prev) => prev.filter((item) => item.id !== channel.id));
      setRuleChannelIds((prev) => prev.filter((id) => id !== channel.id));
      setDigestChannelIds((prev) => prev.filter((id) => id !== channel.id));
      setChannelFeedback({ tone: 'success', text: `Deleted channel "${channel.name}".` });
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setChannelFeedback({ tone: 'error', text: `Delete failed: ${formatError(err)}` });
    } finally {
      setChannelBusyIds((prev) => ({ ...prev, [channel.id]: false }));
    }
  };

  const toggleRuleChannel = (channelId: string) => {
    setRuleChannelIds((prev) =>
      prev.includes(channelId) ? prev.filter((id) => id !== channelId) : [...prev, channelId],
    );
  };

  const toggleDigestChannel = (channelId: string) => {
    setDigestChannelIds((prev) =>
      prev.includes(channelId) ? prev.filter((id) => id !== channelId) : [...prev, channelId],
    );
  };

  const handleCreateRule = async (evt: FormEvent) => {
    evt.preventDefault();
    if (!ruleName.trim()) {
      setRuleFeedback({ tone: 'error', text: 'Enter a rule name.' });
      return;
    }
    if (ruleChannelIds.length === 0) {
      setRuleFeedback({ tone: 'error', text: 'Select at least one target channel.' });
      return;
    }
    const minSources = Number(ruleMinSources);
    const minVelocity = Number(ruleMinVelocity);
    const cooldown = Number(ruleCooldown);
    if (!Number.isInteger(minSources) || minSources < 0) {
      setRuleFeedback({ tone: 'error', text: 'Min sources must be an integer >= 0.' });
      return;
    }
    if (!Number.isFinite(minVelocity) || minVelocity < 0) {
      setRuleFeedback({ tone: 'error', text: 'Min velocity must be a number >= 0.' });
      return;
    }
    if (!Number.isInteger(cooldown) || cooldown < 0) {
      setRuleFeedback({ tone: 'error', text: 'Cooldown must be an integer >= 0.' });
      return;
    }

    setCreatingRule(true);
    setRuleFeedback(null);
    try {
      const created = await createAlertRule({
        name: ruleName.trim(),
        enabled: ruleEnabled,
        criteria: {
          keywords: parseCSV(ruleKeywords),
          exclude_keywords: parseCSV(ruleExcludeKeywords),
          match_mode: ruleMatchMode,
          entities: parseCSV(ruleEntities),
          categories: parseCSV(ruleCategories).map((item) => item.toLowerCase()),
          source_ids: [],
          min_sources: minSources,
          min_velocity: minVelocity,
          blindspot_only: ruleBlindspotOnly,
          blindspot_side: ruleBlindspotOnly ? ruleBlindspotSide : '',
        },
        channel_ids: ruleChannelIds,
        auto_archive: ruleAutoArchive,
        auto_archive_format: ruleArchiveFormat,
        cooldown_seconds: cooldown,
      });
      setRules((prev) => {
        const next = [...prev, created];
        onRulesCountChange?.(next.length);
        return next;
      });
      setRuleName('');
      setRuleKeywords('');
      setRuleExcludeKeywords('');
      setRuleMatchMode('any');
      setRuleEntities('');
      setRuleCategories('');
      setRuleMinSources('0');
      setRuleMinVelocity('0');
      setRuleBlindspotOnly(false);
      setRuleBlindspotSide('');
      setRuleCooldown('3600');
      setRuleAutoArchive(false);
      setRuleArchiveFormat('markdown');
      setRuleEnabled(true);
      setRuleChannelIds([]);
      setRuleFeedback({ tone: 'success', text: `Created alert rule "${created.name}".` });
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setRuleFeedback({ tone: 'error', text: `Create rule failed: ${formatError(err)}` });
    } finally {
      setCreatingRule(false);
    }
  };

  const handleToggleRule = async (rule: AlertRule) => {
    setRuleBusyIds((prev) => ({ ...prev, [rule.id]: true }));
    setRuleFeedback(null);
    try {
      const updated = await updateAlertRule(rule.id, { enabled: !rule.enabled });
      setRules((prev) => prev.map((item) => (item.id === updated.id ? updated : item)));
      setRuleFeedback({
        tone: 'success',
        text: `${updated.enabled ? 'Enabled' : 'Disabled'} rule "${updated.name}".`,
      });
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setRuleFeedback({ tone: 'error', text: `Update failed: ${formatError(err)}` });
    } finally {
      setRuleBusyIds((prev) => ({ ...prev, [rule.id]: false }));
    }
  };

  const handleDeleteRule = async (rule: AlertRule) => {
    setRuleBusyIds((prev) => ({ ...prev, [rule.id]: true }));
    setRuleFeedback(null);
    try {
      await deleteAlertRule(rule.id);
      setConfirmDeleteRuleId(null);
      setRules((prev) => {
        const next = prev.filter((item) => item.id !== rule.id);
        onRulesCountChange?.(next.length);
        return next;
      });
      setRuleFeedback({ tone: 'success', text: `Deleted rule "${rule.name}".` });
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setRuleFeedback({ tone: 'error', text: `Delete failed: ${formatError(err)}` });
    } finally {
      setRuleBusyIds((prev) => ({ ...prev, [rule.id]: false }));
    }
  };

  const handleSaveQuietHours = async (evt: FormEvent) => {
    evt.preventDefault();
    if (!quietTZ.trim() || !quietStart.trim() || !quietEnd.trim()) {
      setScheduleFeedback({ tone: 'error', text: 'Enter timezone, start time, and end time.' });
      return;
    }
    setSavingQuiet(true);
    setScheduleFeedback(null);
    try {
      const saved = await updateSettings({
        quiet_hours: {
          tz: quietTZ.trim(),
          start: quietStart.trim(),
          end: quietEnd.trim(),
        },
      });
      onSettingsChange(saved);
      setScheduleFeedback({
        tone: 'success',
        text: `Saved quiet hours (${quietStart}–${quietEnd} ${quietTZ.trim()}).`,
      });
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setScheduleFeedback({ tone: 'error', text: `Save quiet hours failed: ${formatError(err)}` });
    } finally {
      setSavingQuiet(false);
    }
  };

  const handleClearQuietHours = async () => {
    setSavingQuiet(true);
    setScheduleFeedback(null);
    try {
      const saved = await updateSettings({ quiet_hours: null });
      onSettingsChange(saved);
      setScheduleFeedback({ tone: 'success', text: 'Cleared quiet hours.' });
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setScheduleFeedback({ tone: 'error', text: `Clear quiet hours failed: ${formatError(err)}` });
    } finally {
      setSavingQuiet(false);
    }
  };

  const handleSaveDigestSchedule = async (evt: FormEvent) => {
    evt.preventDefault();
    if (!digestTZ.trim() || !digestMorning.trim() || !digestEvening.trim()) {
      setScheduleFeedback({ tone: 'error', text: 'Enter timezone, morning time, and evening time.' });
      return;
    }
    setSavingDigest(true);
    setScheduleFeedback(null);
    try {
      const saved = await updateSettings({
        digest_schedule: {
          tz: digestTZ.trim(),
          morning: digestMorning.trim(),
          evening: digestEvening.trim(),
          channel_ids: digestChannelIds,
          enabled: digestEnabled,
        },
      });
      onSettingsChange(saved);
      setScheduleFeedback({
        tone: 'success',
        text: `Saved digest schedule (${digestEnabled ? 'enabled' : 'disabled'}).`,
      });
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setScheduleFeedback({ tone: 'error', text: `Save digest schedule failed: ${formatError(err)}` });
    } finally {
      setSavingDigest(false);
    }
  };

  const handleSendDigestNow = async () => {
    setSendingDigest(true);
    setScheduleFeedback(null);
    try {
      const payload = digestChannelIds.length > 0 ? { channel_ids: digestChannelIds } : {};
      const result = await sendAlertDigest(payload);
      setScheduleFeedback({
        tone: result.failed > 0 ? 'error' : 'success',
        text: `Digest complete: ${result.sent} sent, ${result.failed} failed, ${result.clusters_included} clusters included.`,
      });
      void fetchDeliveries();
    } catch (err) {
      if (onUnauthorized?.(err)) return;
      setScheduleFeedback({ tone: 'error', text: `Send digest failed: ${formatError(err)}` });
    } finally {
      setSendingDigest(false);
    }
  };

  return (
    <div className="alerts-stack">
      {/* 1. Channels */}
      <section className="panel" aria-label="Notification channels">
        <div className="panel-header">
          <div>
            <h2 className="panel-title">Notification Channels</h2>
            <p className="panel-subtitle">
              Configure RSS alert feeds, ntfy, webhooks, SMTP, Shoutrrr, or Apprise endpoints.
            </p>
          </div>
          <span className="result-meta">
            {channels.length} channel{channels.length === 1 ? '' : 's'}
          </span>
        </div>

        <div className="panel-body">
          {channelFeedback && (
            <div
              className={`notice-banner notice-mb ${channelFeedback.tone === 'info' ? '' : channelFeedback.tone}`}
              role="status"
            >
              <span>{channelFeedback.text}</span>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setChannelFeedback(null)}
              >
                Dismiss
              </button>
            </div>
          )}

          <form className="auth-setup-box" onSubmit={(evt) => void handleCreateChannel(evt)}>
            <div className="auth-setup-header">
              <h3 className="subsection-title">Add Channel</h3>
            </div>
            <div className="form-grid">
              <div className="field">
                <label htmlFor="al-ch-name">Name</label>
                <input
                  id="al-ch-name"
                  type="text"
                  placeholder="Breaking News ntfy"
                  value={chName}
                  onChange={(evt) => setChName(evt.target.value)}
                  required
                />
              </div>

              <div className="field">
                <label htmlFor="al-ch-type">Channel Type</label>
                <select
                  id="al-ch-type"
                  value={chType}
                  onChange={(evt) => handleChannelTypeChange(evt.target.value as AlertChannelType)}
                >
                  {CHANNEL_TYPE_OPTIONS.map((opt) => (
                    <option key={opt.value} value={opt.value}>
                      {opt.label}
                    </option>
                  ))}
                </select>
              </div>

              <div className="field">
                <label htmlFor="al-ch-secret">Vault Secret Ref (optional)</label>
                <input
                  id="al-ch-secret"
                  type="text"
                  placeholder="notify/ntfy_token"
                  value={chSecretRef}
                  onChange={(evt) => setChSecretRef(evt.target.value)}
                />
              </div>

              {chType === 'ntfy' && (
                <>
                  <div className="field">
                    <label htmlFor="al-ch-ntfy-url">Server URL</label>
                    <input
                      id="al-ch-ntfy-url"
                      type="url"
                      placeholder="https://ntfy.sh"
                      value={chURL}
                      onChange={(evt) => setChURL(evt.target.value)}
                    />
                  </div>
                  <div className="field">
                    <label htmlFor="al-ch-ntfy-topic">Topic</label>
                    <input
                      id="al-ch-ntfy-topic"
                      type="text"
                      placeholder="newspaparr-alerts"
                      value={chTopic}
                      onChange={(evt) => setChTopic(evt.target.value)}
                      required
                    />
                  </div>
                  <div className="field">
                    <label htmlFor="al-ch-ntfy-prio">Priority (optional)</label>
                    <select
                      id="al-ch-ntfy-prio"
                      value={chPriority}
                      onChange={(evt) => setChPriority(evt.target.value)}
                    >
                      <option value="">Default</option>
                      <option value="min">Min</option>
                      <option value="low">Low</option>
                      <option value="default">Normal</option>
                      <option value="high">High</option>
                      <option value="urgent">Urgent</option>
                    </select>
                  </div>
                </>
              )}

              {chType === 'webhook' && (
                <div className="field field-wide">
                  <label htmlFor="al-ch-webhook-url">Webhook URL</label>
                  <input
                    id="al-ch-webhook-url"
                    type="url"
                    placeholder="https://hooks.example.com/newspaparr"
                    value={chURL}
                    onChange={(evt) => setChURL(evt.target.value)}
                    required
                  />
                </div>
              )}

              {chType === 'smtp' && (
                <>
                  <div className="field">
                    <label htmlFor="al-ch-smtp-host">SMTP Host</label>
                    <input
                      id="al-ch-smtp-host"
                      type="text"
                      placeholder="smtp.example.com"
                      value={chHost}
                      onChange={(evt) => setChHost(evt.target.value)}
                      required
                    />
                  </div>
                  <div className="field">
                    <label htmlFor="al-ch-smtp-port">Port</label>
                    <input
                      id="al-ch-smtp-port"
                      type="number"
                      min={1}
                      max={65535}
                      value={chPort}
                      onChange={(evt) => setChPort(evt.target.value)}
                      required
                    />
                  </div>
                  <div className="field">
                    <label htmlFor="al-ch-smtp-user">Username (optional)</label>
                    <input
                      id="al-ch-smtp-user"
                      type="text"
                      placeholder="alerts@example.com"
                      value={chUsername}
                      onChange={(evt) => setChUsername(evt.target.value)}
                    />
                  </div>
                  <div className="field">
                    <label htmlFor="al-ch-smtp-from">From</label>
                    <input
                      id="al-ch-smtp-from"
                      type="email"
                      placeholder="alerts@example.com"
                      value={chFrom}
                      onChange={(evt) => setChFrom(evt.target.value)}
                      required
                    />
                  </div>
                  <div className="field field-wide">
                    <label htmlFor="al-ch-smtp-to">To (comma-separated)</label>
                    <input
                      id="al-ch-smtp-to"
                      type="text"
                      placeholder="reader@example.com"
                      value={chTo}
                      onChange={(evt) => setChTo(evt.target.value)}
                      required
                    />
                  </div>
                </>
              )}

              {chType === 'shoutrrr' && (
                <div className="field field-wide">
                  <label htmlFor="al-ch-shoutrrr-url">Shoutrrr URL</label>
                  <input
                    id="al-ch-shoutrrr-url"
                    type="text"
                    placeholder="discord://token@id"
                    value={chShoutrrrURL}
                    onChange={(evt) => setChShoutrrrURL(evt.target.value)}
                    required
                  />
                </div>
              )}

              {chType === 'apprise' && (
                <>
                  <div className="field">
                    <label htmlFor="al-ch-apprise-url">Apprise API URL</label>
                    <input
                      id="al-ch-apprise-url"
                      type="url"
                      placeholder="https://apprise.example.com/notify"
                      value={chAppriseURL}
                      onChange={(evt) => setChAppriseURL(evt.target.value)}
                    />
                  </div>
                  <div className="field field-wide">
                    <label htmlFor="al-ch-apprise-urls">Target URLs (comma or newline separated)</label>
                    <textarea
                      id="al-ch-apprise-urls"
                      rows={2}
                      placeholder="mailto://user:pass@gmail.com, gotify://host/token"
                      value={chAppriseURLs}
                      onChange={(evt) => setChAppriseURLs(evt.target.value)}
                    />
                  </div>
                </>
              )}

              {chType === 'rss' && (
                <div className="field field-wide">
                  <span className="field-hint">
                    A private RSS token and feed URL are generated once on creation. Store the URL securely in your feed reader.
                  </span>
                </div>
              )}
            </div>

            <div className="alerts-form-footer">
              <label className="field-check">
                <input
                  type="checkbox"
                  checked={chEnabled}
                  onChange={(evt) => setChEnabled(evt.target.checked)}
                />
                Enabled on creation
              </label>
              <button type="submit" className="btn btn-primary" disabled={creatingChannel}>
                {creatingChannel ? 'Creating…' : 'Create Channel'}
              </button>
            </div>
          </form>

          {rssReveal && (
            <div className="secret-reveal-box" role="alert">
              <div className="secret-reveal-head">
                <div>
                  <strong>One-time RSS Feed URL for {rssReveal.channelName}</strong>
                  <div className="cell-sub">
                    Copy this link now. The secret token is not shown again after you dismiss this box.
                  </div>
                </div>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={() => setRssReveal(null)}
                >
                  Dismiss
                </button>
              </div>
              {rssReveal.feedUrl && (
                <div className="secret-reveal-row">
                  <code className="secret-plaintext mono">{rssReveal.feedUrl}</code>
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => void handleCopy('feed_url', rssReveal.feedUrl!)}
                  >
                    {copiedField === 'feed_url' ? 'Copied' : 'Copy Feed URL'}
                  </button>
                </div>
              )}
              {rssReveal.rssToken && (
                <div className="secret-reveal-row">
                  <code className="secret-plaintext mono">{rssReveal.rssToken}</code>
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => void handleCopy('rss_token', rssReveal.rssToken!)}
                  >
                    {copiedField === 'rss_token' ? 'Copied' : 'Copy Token'}
                  </button>
                </div>
              )}
            </div>
          )}
        </div>

        <div className="table-wrap">
          {loadingChannels && channels.length === 0 ? (
            <div className="panel-body">Loading channels…</div>
          ) : channels.length === 0 ? (
            <div className="panel-body">
              <div className="empty-state">
                <h3>No notification channels</h3>
                <p>Add an RSS feed, ntfy topic, webhook, SMTP, Shoutrrr, or Apprise channel above.</p>
              </div>
            </div>
          ) : (
            <table className="data-table">
              <thead>
                <tr>
                  <th>Channel</th>
                  <th>Type</th>
                  <th>Target</th>
                  <th>Status</th>
                  <th>Actions</th>
                </tr>
              </thead>
              <tbody>
                {channels.map((channel) => {
                  const busy = Boolean(channelBusyIds[channel.id]);
                  const testing = Boolean(testingChannelIds[channel.id]);
                  const isConfirming = confirmDeleteChannelId === channel.id;

                  return (
                    <tr key={channel.id}>
                      <td>
                        <div className="cell-primary">{channel.name}</div>
                        <div className="cell-sub mono">
                          {channel.id.slice(0, 8)}
                          {channel.secret_ref ? ` · secret: ${channel.secret_ref}` : ''}
                        </div>
                      </td>
                      <td>
                        <span className="chip">{formatChannelTypeLabel(channel.channel_type)}</span>
                      </td>
                      <td>
                        <div className="truncate alerts-target-cell" title={getChannelConfigSummary(channel)}>
                          {getChannelConfigSummary(channel)}
                        </div>
                        {channel.has_rss_token && (
                          <div className="cell-sub">
                            <span className="chip override">RSS token active</span>
                          </div>
                        )}
                      </td>
                      <td>
                        <span className={`chip ${channel.enabled ? 'ok' : ''}`}>
                          {channel.enabled ? 'Enabled' : 'Disabled'}
                        </span>
                      </td>
                      <td>
                        <div className="btn-group">
                          <button
                            type="button"
                            className="btn btn-sm"
                            disabled={testing || busy}
                            onClick={() => void handleTestChannel(channel)}
                          >
                            {testing ? 'Testing…' : 'Test'}
                          </button>
                          <button
                            type="button"
                            className="btn btn-ghost btn-sm"
                            disabled={busy}
                            onClick={() => void handleToggleChannel(channel)}
                          >
                            {channel.enabled ? 'Disable' : 'Enable'}
                          </button>
                          {isConfirming ? (
                            <>
                              <button
                                type="button"
                                className="btn btn-danger btn-sm"
                                disabled={busy}
                                onClick={() => void handleDeleteChannel(channel)}
                              >
                                {busy ? 'Deleting…' : 'Confirm'}
                              </button>
                              <button
                                type="button"
                                className="btn btn-ghost btn-sm"
                                disabled={busy}
                                onClick={() => setConfirmDeleteChannelId(null)}
                              >
                                Cancel
                              </button>
                            </>
                          ) : (
                            <button
                              type="button"
                              className="btn btn-ghost btn-sm"
                              disabled={busy}
                              onClick={() => setConfirmDeleteChannelId(channel.id)}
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

      {/* 2. Alert Rules */}
      <section className="panel" aria-label="Alert rules">
        <div className="panel-header">
          <div>
            <h2 className="panel-title">Alert Rules</h2>
            <p className="panel-subtitle">
              Match clusters by keywords, entities, categories, velocity, source count, or blindspot status.
            </p>
          </div>
          <span className="result-meta">
            {rules.length} rule{rules.length === 1 ? '' : 's'}
          </span>
        </div>

        <div className="panel-body">
          {ruleFeedback && (
            <div
              className={`notice-banner notice-mb ${ruleFeedback.tone === 'info' ? '' : ruleFeedback.tone}`}
              role="status"
            >
              <span>{ruleFeedback.text}</span>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setRuleFeedback(null)}
              >
                Dismiss
              </button>
            </div>
          )}

          <form className="auth-setup-box" onSubmit={(evt) => void handleCreateRule(evt)}>
            <div className="auth-setup-header">
              <h3 className="subsection-title">Create Rule</h3>
            </div>
            <div className="form-grid">
              <div className="field">
                <label htmlFor="al-rl-name">Rule Name</label>
                <input
                  id="al-rl-name"
                  type="text"
                  placeholder="Major AI Policy Stories"
                  value={ruleName}
                  onChange={(evt) => setRuleName(evt.target.value)}
                  required
                />
              </div>

              <div className="field">
                <label htmlFor="al-rl-mode">Keyword Match Mode</label>
                <select
                  id="al-rl-mode"
                  value={ruleMatchMode}
                  onChange={(evt) => setRuleMatchMode(evt.target.value as AlertMatchMode)}
                >
                  <option value="any">Any keyword (OR)</option>
                  <option value="all">All keywords (AND)</option>
                </select>
              </div>

              <div className="field">
                <label htmlFor="al-rl-cooldown">Cooldown (seconds)</label>
                <input
                  id="al-rl-cooldown"
                  type="number"
                  min={0}
                  step={60}
                  value={ruleCooldown}
                  onChange={(evt) => setRuleCooldown(evt.target.value)}
                />
              </div>

              <div className="field field-wide">
                <label htmlFor="al-rl-kw">Keywords (CSV)</label>
                <input
                  id="al-rl-kw"
                  type="text"
                  placeholder="sanctions, semiconductor, tariff"
                  value={ruleKeywords}
                  onChange={(evt) => setRuleKeywords(evt.target.value)}
                />
              </div>

              <div className="field">
                <label htmlFor="al-rl-exkw">Exclude Keywords (CSV)</label>
                <input
                  id="al-rl-exkw"
                  type="text"
                  placeholder="opinion, podcast"
                  value={ruleExcludeKeywords}
                  onChange={(evt) => setRuleExcludeKeywords(evt.target.value)}
                />
              </div>

              <div className="field">
                <label htmlFor="al-rl-ent">Entities (CSV)</label>
                <input
                  id="al-rl-ent"
                  type="text"
                  placeholder="OpenAI, Federal Reserve"
                  value={ruleEntities}
                  onChange={(evt) => setRuleEntities(evt.target.value)}
                />
              </div>

              <div className="field">
                <label htmlFor="al-rl-cat">Categories (CSV)</label>
                <input
                  id="al-rl-cat"
                  type="text"
                  placeholder="world, politics, technology"
                  value={ruleCategories}
                  onChange={(evt) => setRuleCategories(evt.target.value)}
                />
              </div>

              <div className="field">
                <label htmlFor="al-rl-min-src">Min Sources</label>
                <input
                  id="al-rl-min-src"
                  type="number"
                  min={0}
                  step={1}
                  value={ruleMinSources}
                  onChange={(evt) => setRuleMinSources(evt.target.value)}
                />
              </div>

              <div className="field">
                <label htmlFor="al-rl-min-vel">Min Velocity</label>
                <input
                  id="al-rl-min-vel"
                  type="number"
                  min={0}
                  step={0.1}
                  value={ruleMinVelocity}
                  onChange={(evt) => setRuleMinVelocity(evt.target.value)}
                />
              </div>

              <div className="field">
                <label htmlFor="al-rl-bs-side">Blindspot Side</label>
                <select
                  id="al-rl-bs-side"
                  value={ruleBlindspotSide}
                  disabled={!ruleBlindspotOnly}
                  onChange={(evt) => setRuleBlindspotSide(evt.target.value as AlertBlindspotSide)}
                >
                  <option value="">Either side</option>
                  <option value="left">Left blindspot</option>
                  <option value="right">Right blindspot</option>
                </select>
              </div>

              <div className="field">
                <label htmlFor="al-rl-arch-fmt">Auto-Archive Format</label>
                <select
                  id="al-rl-arch-fmt"
                  value={ruleArchiveFormat}
                  disabled={!ruleAutoArchive}
                  onChange={(evt) => setRuleArchiveFormat(evt.target.value as ArchiveFormat)}
                >
                  {ARCHIVE_FORMAT_OPTIONS.map((opt) => (
                    <option key={opt.value} value={opt.value}>
                      {opt.label}
                    </option>
                  ))}
                </select>
              </div>
            </div>

            <div className="alerts-rule-options">
              <label className="field-check">
                <input
                  type="checkbox"
                  checked={ruleBlindspotOnly}
                  onChange={(evt) => setRuleBlindspotOnly(evt.target.checked)}
                />
                Blindspot only
              </label>
              <label className="field-check">
                <input
                  type="checkbox"
                  checked={ruleAutoArchive}
                  onChange={(evt) => setRuleAutoArchive(evt.target.checked)}
                />
                Auto-archive matching lead article
              </label>
              <label className="field-check">
                <input
                  type="checkbox"
                  checked={ruleEnabled}
                  onChange={(evt) => setRuleEnabled(evt.target.checked)}
                />
                Enabled on creation
              </label>
            </div>

            <div className="alerts-channel-select">
              <span className="field-label">Target Channels</span>
              {channels.length === 0 ? (
                <span className="field-hint">Create at least one notification channel first.</span>
              ) : (
                <div className="scope-checkbox-grid">
                  {channels.map((ch) => (
                    <label key={ch.id} className="field-check">
                      <input
                        type="checkbox"
                        checked={ruleChannelIds.includes(ch.id)}
                        onChange={() => toggleRuleChannel(ch.id)}
                      />
                      {ch.name}
                      <span className="chip">{formatChannelTypeLabel(ch.channel_type)}</span>
                    </label>
                  ))}
                </div>
              )}
            </div>

            <div className="alerts-form-footer">
              <span className="result-meta">
                {ruleChannelIds.length} channel{ruleChannelIds.length === 1 ? '' : 's'} selected
              </span>
              <button
                type="submit"
                className="btn btn-primary"
                disabled={creatingRule || channels.length === 0}
              >
                {creatingRule ? 'Creating…' : 'Create Rule'}
              </button>
            </div>
          </form>
        </div>

        <div className="table-wrap">
          {loadingRules && rules.length === 0 ? (
            <div className="panel-body">Loading rules…</div>
          ) : rules.length === 0 ? (
            <div className="panel-body">
              <div className="empty-state">
                <h3>No alert rules</h3>
                <p>Create a rule above to trigger notifications when matching clusters appear.</p>
              </div>
            </div>
          ) : (
            <table className="data-table">
              <thead>
                <tr>
                  <th>Rule &amp; Criteria</th>
                  <th>Channels</th>
                  <th>Cooldown / Last Triggered</th>
                  <th>Status</th>
                  <th>Actions</th>
                </tr>
              </thead>
              <tbody>
                {rules.map((rule) => {
                  const busy = Boolean(ruleBusyIds[rule.id]);
                  const isConfirming = confirmDeleteRuleId === rule.id;
                  const c = rule.criteria;
                  return (
                    <tr key={rule.id}>
                      <td>
                        <div className="cell-primary">{rule.name}</div>
                        <div className="alerts-criteria-chips">
                          {asArray(c.keywords).length > 0 && (
                            <span className="chip">
                              {c.match_mode === 'all' ? 'ALL' : 'ANY'}: {c.keywords.join(', ')}
                            </span>
                          )}
                          {asArray(c.exclude_keywords).length > 0 && (
                            <span className="chip err">− {c.exclude_keywords.join(', ')}</span>
                          )}
                          {asArray(c.entities).length > 0 && (
                            <span className="chip">Entities: {c.entities.join(', ')}</span>
                          )}
                          {asArray(c.categories).length > 0 && (
                            <span className="chip">Cat: {c.categories.join(', ')}</span>
                          )}
                          {c.min_sources > 0 && (
                            <span className="chip">≥ {c.min_sources} src</span>
                          )}
                          {c.min_velocity > 0 && (
                            <span className="chip">vel ≥ {c.min_velocity}</span>
                          )}
                          {c.blindspot_only && (
                            <span className="chip warn">
                              Blindspot{c.blindspot_side ? `: ${c.blindspot_side}` : ''}
                            </span>
                          )}
                          {rule.auto_archive && (
                            <span className="chip override">
                              Auto-archive ({rule.auto_archive_format})
                            </span>
                          )}
                        </div>
                      </td>
                      <td>
                        <div className="btn-group">
                          {asArray(rule.channel_ids).map((id) => {
                            const ch = channelById.get(id);
                            return (
                              <span key={id} className="chip">
                                {ch ? ch.name : id.slice(0, 8)}
                              </span>
                            );
                          })}
                        </div>
                      </td>
                      <td>
                        <div className="mono">{formatCooldown(rule.cooldown_seconds)}</div>
                        <div className="cell-sub">
                          {rule.last_triggered_at ? (
                            <time
                              dateTime={formatExactTime(rule.last_triggered_at)}
                              title={formatExactTime(rule.last_triggered_at)}
                            >
                              {formatRelativeTime(rule.last_triggered_at)}
                            </time>
                          ) : (
                            'Never triggered'
                          )}
                        </div>
                      </td>
                      <td>
                        <span className={`chip ${rule.enabled ? 'ok' : ''}`}>
                          {rule.enabled ? 'Enabled' : 'Disabled'}
                        </span>
                      </td>
                      <td>
                        <div className="btn-group">
                          <button
                            type="button"
                            className="btn btn-ghost btn-sm"
                            disabled={busy}
                            onClick={() => void handleToggleRule(rule)}
                          >
                            {rule.enabled ? 'Disable' : 'Enable'}
                          </button>
                          {isConfirming ? (
                            <>
                              <button
                                type="button"
                                className="btn btn-danger btn-sm"
                                disabled={busy}
                                onClick={() => void handleDeleteRule(rule)}
                              >
                                {busy ? 'Deleting…' : 'Confirm'}
                              </button>
                              <button
                                type="button"
                                className="btn btn-ghost btn-sm"
                                disabled={busy}
                                onClick={() => setConfirmDeleteRuleId(null)}
                              >
                                Cancel
                              </button>
                            </>
                          ) : (
                            <button
                              type="button"
                              className="btn btn-ghost btn-sm"
                              disabled={busy}
                              onClick={() => setConfirmDeleteRuleId(rule.id)}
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

      {/* 3. Quiet Hours & Digest Schedule */}
      <section className="panel" aria-label="Quiet hours and digest schedule">
        <div className="panel-header">
          <div>
            <h2 className="panel-title">Quiet Hours &amp; Digest Schedule</h2>
            <p className="panel-subtitle">
              Suppress non-urgent deliveries overnight and schedule automated news digests.
            </p>
          </div>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={sendingDigest}
            onClick={() => void handleSendDigestNow()}
          >
            {sendingDigest ? 'Sending…' : 'Send Digest Now'}
          </button>
        </div>

        <div className="panel-body">
          {scheduleFeedback && (
            <div
              className={`notice-banner notice-mb ${scheduleFeedback.tone === 'info' ? '' : scheduleFeedback.tone}`}
              role="status"
            >
              <span>{scheduleFeedback.text}</span>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setScheduleFeedback(null)}
              >
                Dismiss
              </button>
            </div>
          )}

          <div className="alerts-schedule-grid">
            <form className="auth-setup-box" onSubmit={(evt) => void handleSaveQuietHours(evt)}>
              <div className="auth-setup-header">
                <h3 className="subsection-title">Quiet Hours</h3>
                <p className="field-hint">
                  {settings?.quiet_hours
                    ? `Active: ${settings.quiet_hours.start}–${settings.quiet_hours.end} (${settings.quiet_hours.tz})`
                    : 'No quiet hours configured.'}
                </p>
              </div>
              <div className="form-grid">
                <div className="field field-wide">
                  <label htmlFor="al-qh-tz">Timezone (IANA)</label>
                  <input
                    id="al-qh-tz"
                    type="text"
                    placeholder="America/New_York"
                    value={quietTZ}
                    onChange={(evt) => setQuietTZ(evt.target.value)}
                    required
                  />
                </div>
                <div className="field">
                  <label htmlFor="al-qh-start">Start</label>
                  <input
                    id="al-qh-start"
                    type="time"
                    value={quietStart}
                    onChange={(evt) => setQuietStart(evt.target.value)}
                    required
                  />
                </div>
                <div className="field">
                  <label htmlFor="al-qh-end">End</label>
                  <input
                    id="al-qh-end"
                    type="time"
                    value={quietEnd}
                    onChange={(evt) => setQuietEnd(evt.target.value)}
                    required
                  />
                </div>
              </div>
              <div className="alerts-form-footer">
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  disabled={savingQuiet || !settings?.quiet_hours}
                  onClick={() => void handleClearQuietHours()}
                >
                  Clear Quiet Hours
                </button>
                <button type="submit" className="btn btn-primary btn-sm" disabled={savingQuiet}>
                  {savingQuiet ? 'Saving…' : 'Save Quiet Hours'}
                </button>
              </div>
            </form>

            <form
              className="auth-setup-box"
              onSubmit={(evt) => void handleSaveDigestSchedule(evt)}
            >
              <div className="auth-setup-header">
                <h3 className="subsection-title">Digest Schedule</h3>
                <p className="field-hint">
                  Send morning and evening roundups to selected channels.
                </p>
              </div>
              <div className="form-grid">
                <div className="field field-wide">
                  <label htmlFor="al-dg-tz">Timezone (IANA)</label>
                  <input
                    id="al-dg-tz"
                    type="text"
                    placeholder="America/New_York"
                    value={digestTZ}
                    onChange={(evt) => setDigestTZ(evt.target.value)}
                    required
                  />
                </div>
                <div className="field">
                  <label htmlFor="al-dg-morning">Morning</label>
                  <input
                    id="al-dg-morning"
                    type="time"
                    value={digestMorning}
                    onChange={(evt) => setDigestMorning(evt.target.value)}
                    required
                  />
                </div>
                <div className="field">
                  <label htmlFor="al-dg-evening">Evening</label>
                  <input
                    id="al-dg-evening"
                    type="time"
                    value={digestEvening}
                    onChange={(evt) => setDigestEvening(evt.target.value)}
                    required
                  />
                </div>
              </div>

              <div className="alerts-channel-select">
                <span className="field-label">Digest Channels</span>
                {channels.length === 0 ? (
                  <span className="field-hint">No channels available.</span>
                ) : (
                  <div className="scope-checkbox-grid">
                    {channels.map((ch) => (
                      <label key={ch.id} className="field-check">
                        <input
                          type="checkbox"
                          checked={digestChannelIds.includes(ch.id)}
                          onChange={() => toggleDigestChannel(ch.id)}
                        />
                        {ch.name}
                      </label>
                    ))}
                  </div>
                )}
              </div>

              <div className="alerts-form-footer">
                <label className="field-check">
                  <input
                    type="checkbox"
                    checked={digestEnabled}
                    onChange={(evt) => setDigestEnabled(evt.target.checked)}
                  />
                  Schedule enabled
                </label>
                <button type="submit" className="btn btn-primary btn-sm" disabled={savingDigest}>
                  {savingDigest ? 'Saving…' : 'Save Digest Schedule'}
                </button>
              </div>
            </form>
          </div>
        </div>
      </section>

      {/* 4. Delivery Audit Log */}
      <section className="panel" aria-label="Alert delivery audit log">
        <div className="panel-header">
          <div>
            <h2 className="panel-title">Delivery Audit Log</h2>
            <p className="panel-subtitle">
              Recent alert notifications, suppressed quiet-hours events, and failures.
            </p>
          </div>
          <div className="btn-group">
            <span className="result-meta">
              {deliveries.length} entr{deliveries.length === 1 ? 'y' : 'ies'}
            </span>
            <button
              type="button"
              className="btn btn-sm"
              disabled={loadingDeliveries}
              onClick={() => void fetchDeliveries()}
            >
              {loadingDeliveries ? 'Refreshing…' : 'Refresh'}
            </button>
          </div>
        </div>

        {deliveryFeedback && (
          <div className="panel-body panel-body-tight">
            <div
              className={`notice-banner ${deliveryFeedback.tone === 'info' ? '' : deliveryFeedback.tone}`}
              role="status"
            >
              <span>{deliveryFeedback.text}</span>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setDeliveryFeedback(null)}
              >
                Dismiss
              </button>
            </div>
          </div>
        )}

        <div className="table-wrap">
          {loadingDeliveries && deliveries.length === 0 ? (
            <div className="panel-body">Loading delivery log…</div>
          ) : deliveries.length === 0 ? (
            <div className="panel-body">
              <div className="empty-state">
                <h3>No deliveries logged</h3>
                <p>Send a test notification, trigger a rule, or run a digest to populate the log.</p>
              </div>
            </div>
          ) : (
            <table className="data-table">
              <thead>
                <tr>
                  <th>Status</th>
                  <th>Rule</th>
                  <th>Channel</th>
                  <th>Cluster</th>
                  <th>Dedupe Key</th>
                  <th>Time</th>
                </tr>
              </thead>
              <tbody>
                {deliveries.map((delivery) => {
                  const ts = delivery.sent_at || delivery.created_at;
                  return (
                    <tr key={delivery.id}>
                      <td>
                        <span
                          className={`chip ${getDeliveryStatusTone(delivery.status)}`}
                          title={delivery.error_message || undefined}
                        >
                          {delivery.status}
                        </span>
                        {delivery.error_message && (
                          <div className="cell-error" title={delivery.error_message}>
                            {delivery.error_message}
                          </div>
                        )}
                      </td>
                      <td>{delivery.rule_name || '—'}</td>
                      <td>{delivery.channel_name || '—'}</td>
                      <td>
                        <div
                          className="truncate alerts-target-cell"
                          title={delivery.cluster_headline || undefined}
                        >
                          {delivery.cluster_headline || '—'}
                        </div>
                      </td>
                      <td className="mono">
                        <span className="alerts-dedupe" title={delivery.dedupe_key}>
                          {delivery.dedupe_key.length > 20
                            ? `${delivery.dedupe_key.slice(0, 20)}…`
                            : delivery.dedupe_key}
                        </span>
                      </td>
                      <td>
                        <time
                          dateTime={formatExactTime(ts)}
                          title={formatExactTime(ts)}
                        >
                          {formatRelativeTime(ts)}
                        </time>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
        </div>
      </section>
    </div>
  );
}
