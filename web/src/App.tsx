import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { ChangeEvent, FormEvent } from 'react';
import {
  APIError,
  createArchive,
  createFeed,
  deleteFeed,
  deleteRatingPack,
  deleteSourceOverride,
  getAuthStatus,
  getCluster,
  getHealth,
  getOPMLExportURL,
  getSettings,
  importOPML,
  listAdapters,
  listAlertDeliveries,
  listArchives,
  listArticles,
  listClusters,
  listFeeds,
  listRatingPacks,
  listSources,
  loginAuth,
  logoutAuth,
  pollFeed,
  putSourceOverride,
  recomputeClusters,
  subscribeEvents,
  updateArticleState,
  updateFeed,
  updateRatingPack,
  updateSettings,
} from './api';
import type {
  AdapterRecord,
  AppSettings,
  ArchiveRecord,
  ArticleRecord,
  ArticleStateResponse,
  AuthStatus,
  ClusterDetail,
  ClusterQuery,
  ClusterSummary,
  EnrichedArticle,
  FeedRecord,
  HealthResponse,
  LeanBucket,
  PollFeedResult,
  RatingPackRecord,
  SourceOverrideInput,
  SourceRecord,
  SSEStatus,
} from './api';
import AlertsPanel from './components/AlertsPanel';
import ArchivesPanel from './components/ArchivesPanel';
import BiasComparisonView from './components/BiasComparisonView';
import ClusterCard from './components/ClusterCard';
import ReaderModal from './components/ReaderModal';
import type { ReaderTarget } from './components/ReaderModal';
import SettingsDrawer from './components/SettingsDrawer';
import VaultSecurityPanel from './components/VaultSecurityPanel';
import {
  LEAN_LABELS,
  LEAN_OPTIONS,
  asArray,
  formatError,
  formatExactTime,
  formatFactuality,
  formatHTTPStatusTone,
  formatInterval,
  formatPercent,
  formatRelativeTime,
  hasUserOverride,
  normalizeDomain,
  normalizeLean,
  parseArticleCategories,
  safeExternalURL,
} from './utils';

type TabKey = 'feed' | 'sources' | 'adapters' | 'alerts' | 'archives' | 'security';
type FeedViewMode = 'clusters' | 'articles';
type WindowOption = '1h' | '24h' | '7d' | '30d' | 'all';
type SortOption = 'trending' | 'recent' | 'sources';
type BlindspotFilter = '' | 'any' | 'left' | 'right';

const CATEGORIES = [
  'All',
  'World',
  'Politics',
  'Business',
  'Technology',
  'Science',
  'Local',
] as const;

const FEED_CATEGORY_OPTIONS = [
  'world',
  'politics',
  'business',
  'technology',
  'science',
  'local',
] as const;

const WINDOW_OPTIONS: { value: WindowOption; label: string }[] = [
  { value: '1h', label: '1h' },
  { value: '24h', label: '24h' },
  { value: '7d', label: '7d' },
  { value: '30d', label: '30d' },
  { value: 'all', label: 'All' },
];

const SORT_OPTIONS: { value: SortOption; label: string }[] = [
  { value: 'trending', label: 'Trending' },
  { value: 'recent', label: 'Most Recent' },
  { value: 'sources', label: 'Most Sources' },
];

const FILTER_LEAN_OPTIONS: Exclude<LeanBucket, 'unknown'>[] = [
  'left',
  'lean_left',
  'center',
  'lean_right',
  'right',
];

const FACTUALITY_PRESETS = [
  { value: 0, label: 'Any' },
  { value: 0.5, label: '50%+' },
  { value: 0.7, label: '70%+' },
  { value: 0.8, label: '80%+' },
  { value: 0.9, label: '90%+' },
];

interface NoticeState {
  tone: 'info' | 'success' | 'error';
  text: string;
}

interface OverrideDraft {
  lean: string;
  factuality: string;
  ownership: string;
  funding_type: string;
  is_wire_service: boolean;
  notes: string;
}

interface ClusterFilters {
  window: WindowOption;
  sort: SortOption;
  lean: '' | Exclude<LeanBucket, 'unknown'>;
  minFactuality: number;
  sourceId: string;
  blindspot: BlindspotFilter;
}

const DEFAULT_CLUSTER_FILTERS: ClusterFilters = {
  window: 'all',
  sort: 'trending',
  lean: '',
  minFactuality: 0,
  sourceId: '',
  blindspot: '',
};

function BrandIcon() {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" aria-hidden="true">
      <rect x="3" y="4" width="18" height="16" rx="2" stroke="currentColor" strokeWidth="1.8" />
      <line x1="6.5" y1="8.5" x2="17.5" y2="8.5" stroke="currentColor" strokeWidth="1.8" />
      <line x1="6.5" y1="12.5" x2="12" y2="12.5" stroke="currentColor" strokeWidth="1.6" />
      <line x1="6.5" y1="16" x2="12" y2="16" stroke="currentColor" strokeWidth="1.6" />
      <rect x="14" y="11.7" width="3.5" height="4.8" rx="0.5" fill="currentColor" />
    </svg>
  );
}

function ArticleThumbnail({ src, alt }: { src: string; alt: string }) {
  const [hidden, setHidden] = useState(false);
  if (hidden) return null;
  return (
    <img
      src={src}
      alt={alt}
      className="article-thumb"
      loading="lazy"
      onError={() => setHidden(true)}
    />
  );
}

export default function App() {
  // Auth gate state
  const [authStatus, setAuthStatus] = useState<AuthStatus | null>(null);
  const [authLoading, setAuthLoading] = useState(true);
  const [authError, setAuthError] = useState<string | null>(null);
  const [loginUsername, setLoginUsername] = useState('admin');
  const [loginPassword, setLoginPassword] = useState('');
  const [loginTOTPCode, setLoginTOTPCode] = useState('');
  const [loginRequiresTOTP, setLoginRequiresTOTP] = useState(false);
  const [loggingIn, setLoggingIn] = useState(false);

  const [activeTab, setActiveTab] = useState<TabKey>('feed');
  const [feedView, setFeedView] = useState<FeedViewMode>('clusters');
  const [activeCategory, setActiveCategory] = useState<string>('All');
  const [sseStatus, setSseStatus] = useState<SSEStatus>('connecting');
  const [lastEventLabel, setLastEventLabel] = useState<string | null>(null);

  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [sources, setSources] = useState<SourceRecord[]>([]);
  const [feeds, setFeeds] = useState<FeedRecord[]>([]);
  const [adapters, setAdapters] = useState<AdapterRecord[]>([]);
  const [ratingPacks, setRatingPacks] = useState<RatingPackRecord[]>([]);
  const [articles, setArticles] = useState<ArticleRecord[]>([]);
  const [clusters, setClusters] = useState<ClusterSummary[]>([]);
  const [archives, setArchives] = useState<ArchiveRecord[]>([]);
  const [loadingArchives, setLoadingArchives] = useState<boolean>(false);
  const [alertDeliveriesCount, setAlertDeliveriesCount] = useState<number>(0);
  const [alertsRefreshKey, setAlertsRefreshKey] = useState<number>(0);

  // Reader modal & article quick actions state
  const [readerTarget, setReaderTarget] = useState<ReaderTarget | null>(null);
  const [stateBusyIds, setStateBusyIds] = useState<Record<string, boolean>>({});
  const [archivingIds, setArchivingIds] = useState<Record<string, boolean>>({});

  // Cluster comparison view state
  const [selectedClusterId, setSelectedClusterId] = useState<string | null>(null);
  const [clusterDetail, setClusterDetail] = useState<ClusterDetail | null>(null);
  const [loadingClusterDetail, setLoadingClusterDetail] = useState(false);
  const [clusterDetailError, setClusterDetailError] = useState<string | null>(null);

  // Faceted filter drawer state
  const [filtersOpen, setFiltersOpen] = useState(false);
  const [filters, setFilters] = useState<ClusterFilters>(DEFAULT_CLUSTER_FILTERS);
  const [recomputing, setRecomputing] = useState(false);

  // Settings drawer state
  const [settings, setSettings] = useState<AppSettings | null>(null);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [savingSettings, setSavingSettings] = useState(false);
  const [settingsError, setSettingsError] = useState<string | null>(null);

  const [loadingCore, setLoadingCore] = useState<boolean>(true);
  const [loadingArticles, setLoadingArticles] = useState<boolean>(true);
  const [loadingClusters, setLoadingClusters] = useState<boolean>(true);
  const [notice, setNotice] = useState<NoticeState | null>(null);

  // Feed search
  const [searchDraft, setSearchDraft] = useState<string>('');
  const [searchQuery, setSearchQuery] = useState<string>('');

  // Add feed form
  const [feedName, setFeedName] = useState('');
  const [feedURL, setFeedURL] = useState('');
  const [feedCategory, setFeedCategory] = useState<string>('world');
  const [feedSourceID, setFeedSourceID] = useState('');
  const [feedInterval, setFeedInterval] = useState('900');
  const [addingFeed, setAddingFeed] = useState(false);

  // Per-feed UI state
  const [pollingIds, setPollingIds] = useState<Record<string, boolean>>({});
  const [pollResults, setPollResults] = useState<Record<string, PollFeedResult>>({});
  const [confirmDeleteFeedId, setConfirmDeleteFeedId] = useState<string | null>(null);
  const [importingOPML, setImportingOPML] = useState(false);
  const opmlInputRef = useRef<HTMLInputElement | null>(null);

  // Source override editor
  const [editingSourceId, setEditingSourceId] = useState<string | null>(null);
  const [overrideDraft, setOverrideDraft] = useState<OverrideDraft>({
    lean: '',
    factuality: '',
    ownership: '',
    funding_type: '',
    is_wire_service: false,
    notes: '',
  });
  const [savingOverride, setSavingOverride] = useState(false);

  // Adapters & rating packs UI state
  const [expandedAdapterIds, setExpandedAdapterIds] = useState<Record<string, boolean>>({});
  const [priorityDrafts, setPriorityDrafts] = useState<Record<string, string>>({});
  const [savingPackIds, setSavingPackIds] = useState<Record<string, boolean>>({});
  const [confirmDeletePackId, setConfirmDeletePackId] = useState<string | null>(null);

  const clusterQuery = useMemo<ClusterQuery>(
    () => ({
      category: activeCategory !== 'All' ? activeCategory.toLowerCase() : undefined,
      blindspot: filters.blindspot || undefined,
      lean: filters.lean || undefined,
      min_factuality: filters.minFactuality > 0 ? filters.minFactuality : undefined,
      source_id: filters.sourceId || undefined,
      window: filters.window !== 'all' ? filters.window : undefined,
      q: searchQuery.trim() || undefined,
      sort: filters.sort,
      limit: 50,
    }),
    [activeCategory, filters, searchQuery],
  );

  const activeFilterCount = useMemo(() => {
    let count = 0;
    if (filters.window !== 'all') count += 1;
    if (filters.sort !== 'trending') count += 1;
    if (filters.lean !== '') count += 1;
    if (filters.minFactuality > 0) count += 1;
    if (filters.sourceId !== '') count += 1;
    if (filters.blindspot !== '') count += 1;
    return count;
  }, [filters]);

  const searchQueryRef = useRef(searchQuery);
  searchQueryRef.current = searchQuery;
  const clusterQueryRef = useRef(clusterQuery);
  clusterQueryRef.current = clusterQuery;
  const selectedClusterIdRef = useRef(selectedClusterId);
  selectedClusterIdRef.current = selectedClusterId;
  const sseRefreshTimerRef = useRef<number | null>(null);
  const sseClusterRefreshRef = useRef<boolean>(false);
  const sseArchiveRefreshRef = useRef<boolean>(false);
  const sseAlertRefreshRef = useRef<boolean>(false);

  const authAllowed =
    !authLoading && authStatus !== null && (!authStatus.auth_required || authStatus.authenticated);

  const checkAuthStatus = useCallback(async () => {
    setAuthLoading(true);
    setAuthError(null);
    try {
      const status = await getAuthStatus();
      setAuthStatus(status);
    } catch (err) {
      setAuthError(formatError(err));
      setAuthStatus(null);
    } finally {
      setAuthLoading(false);
    }
  }, []);

  const handleUnauthorized = useCallback(
    (err: unknown): boolean => {
      if (err instanceof APIError && err.status === 401) {
        void checkAuthStatus();
        return true;
      }
      return false;
    },
    [checkAuthStatus],
  );

  const refreshAuthStatusSilently = useCallback(async () => {
    try {
      const status = await getAuthStatus();
      setAuthStatus(status);
    } catch (err) {
      handleUnauthorized(err);
    }
  }, [handleUnauthorized]);

  const fetchCoreData = useCallback(async () => {
    try {
      const [healthData, sourcesData, feedsData, adaptersData, packsData] =
        await Promise.all([
          getHealth(),
          listSources(),
          listFeeds(),
          listAdapters(),
          listRatingPacks(),
        ]);
      setHealth(healthData);
      setSources(asArray(sourcesData));
      setFeeds(asArray(feedsData));
      setAdapters(asArray(adaptersData));
      const packs = asArray(packsData);
      setRatingPacks(packs);
      setPriorityDrafts((prev) => {
        const next = { ...prev };
        for (const pack of packs) {
          if (next[pack.id] === undefined) {
            next[pack.id] = String(pack.priority);
          }
        }
        return next;
      });
    } catch (err) {
      if (handleUnauthorized(err)) return;
      setNotice({ tone: 'error', text: `Failed to load server data: ${formatError(err)}` });
    } finally {
      setLoadingCore(false);
    }
  }, [handleUnauthorized]);

  const fetchSettingsData = useCallback(
    async (surfaceError = false) => {
      try {
        const data = await getSettings();
        setSettings(data);
        setSettingsError(null);
      } catch (err) {
        if (handleUnauthorized(err)) return;
        if (surfaceError) {
          setSettingsError(`Failed to load settings: ${formatError(err)}`);
        }
      }
    },
    [handleUnauthorized],
  );

  const fetchArticles = useCallback(
    async (query: string) => {
      setLoadingArticles(true);
      try {
        const items = await listArticles(query, 100);
        setArticles(asArray(items));
      } catch (err) {
        if (handleUnauthorized(err)) return;
        setNotice({ tone: 'error', text: `Failed to load articles: ${formatError(err)}` });
      } finally {
        setLoadingArticles(false);
      }
    },
    [handleUnauthorized],
  );

  const fetchClusters = useCallback(
    async (query: ClusterQuery) => {
      setLoadingClusters(true);
      try {
        const items = await listClusters(query);
        setClusters(asArray(items));
      } catch (err) {
        if (handleUnauthorized(err)) return;
        setNotice({ tone: 'error', text: `Failed to load clusters: ${formatError(err)}` });
      } finally {
        setLoadingClusters(false);
      }
    },
    [handleUnauthorized],
  );

  const fetchArchives = useCallback(async () => {
    setLoadingArchives(true);
    try {
      const items = await listArchives();
      setArchives(asArray(items));
    } catch (err) {
      if (handleUnauthorized(err)) return;
      setNotice({ tone: 'error', text: `Failed to load archives: ${formatError(err)}` });
    } finally {
      setLoadingArchives(false);
    }
  }, [handleUnauthorized]);

  const fetchAlertDeliveriesCount = useCallback(async () => {
    try {
      const items = await listAlertDeliveries(50);
      setAlertDeliveriesCount(asArray(items).length);
    } catch (err) {
      if (handleUnauthorized(err)) return;
    }
  }, [handleUnauthorized]);

  const fetchClusterDetail = useCallback(
    async (clusterId: string) => {
      setLoadingClusterDetail(true);
      setClusterDetailError(null);
      try {
        const data = await getCluster(clusterId);
        if (selectedClusterIdRef.current === clusterId) {
          setClusterDetail(data);
        }
      } catch (err) {
        if (handleUnauthorized(err)) return;
        if (selectedClusterIdRef.current === clusterId) {
          setClusterDetailError(formatError(err));
        }
      } finally {
        if (selectedClusterIdRef.current === clusterId) {
          setLoadingClusterDetail(false);
        }
      }
    },
    [handleUnauthorized],
  );

  useEffect(() => {
    void checkAuthStatus();
  }, [checkAuthStatus]);

  useEffect(() => {
    if (!authAllowed) return;
    void fetchCoreData();
    void fetchSettingsData(false);
    void fetchArchives();
    void fetchAlertDeliveriesCount();
  }, [authAllowed, fetchAlertDeliveriesCount, fetchArchives, fetchCoreData, fetchSettingsData]);

  useEffect(() => {
    const timer = window.setTimeout(() => {
      setSearchQuery(searchDraft);
    }, 240);
    return () => window.clearTimeout(timer);
  }, [searchDraft]);

  useEffect(() => {
    if (!authAllowed) return;
    void fetchArticles(searchQuery);
  }, [authAllowed, fetchArticles, searchQuery]);

  useEffect(() => {
    if (!authAllowed) return;
    void fetchClusters(clusterQuery);
  }, [authAllowed, fetchClusters, clusterQuery]);

  useEffect(() => {
    if (!authAllowed) return;
    const unsubscribe = subscribeEvents({
      onStatus: setSseStatus,
      onEvent: ({ event, data }) => {
        setLastEventLabel(event);
        if (event === 'cluster.updated' || event === 'feed.polled') {
          sseClusterRefreshRef.current = true;
        }
        if (event === 'archive.completed') {
          sseArchiveRefreshRef.current = true;
        }
        if (event === 'alert.fired') {
          sseAlertRefreshRef.current = true;
          let detailText = 'New alert triggered.';
          if (data && typeof data === 'object') {
            const payload = data as {
              rule_name?: unknown;
              headline?: unknown;
              cluster_headline?: unknown;
            };
            const ruleName = typeof payload.rule_name === 'string' ? payload.rule_name.trim() : '';
            const headline =
              typeof payload.cluster_headline === 'string'
                ? payload.cluster_headline.trim()
                : typeof payload.headline === 'string'
                  ? payload.headline.trim()
                  : '';
            if (ruleName && headline) {
              detailText = `Alert fired (${ruleName}): ${headline}`;
            } else if (ruleName) {
              detailText = `Alert fired: ${ruleName}`;
            } else if (headline) {
              detailText = `Alert fired: ${headline}`;
            }
          }
          setNotice({ tone: 'info', text: detailText });
        }
        if (sseRefreshTimerRef.current !== null) {
          window.clearTimeout(sseRefreshTimerRef.current);
        }
        sseRefreshTimerRef.current = window.setTimeout(() => {
          const shouldRefreshClusters = sseClusterRefreshRef.current;
          const shouldRefreshArchives = sseArchiveRefreshRef.current;
          const shouldRefreshAlerts = sseAlertRefreshRef.current;
          sseClusterRefreshRef.current = false;
          sseArchiveRefreshRef.current = false;
          sseAlertRefreshRef.current = false;
          if (shouldRefreshArchives) {
            void fetchArchives();
          }
          if (shouldRefreshAlerts) {
            void fetchAlertDeliveriesCount();
            setAlertsRefreshKey((prev) => prev + 1);
          }
          void fetchCoreData();
          void fetchArticles(searchQueryRef.current);
          if (shouldRefreshClusters) {
            void fetchClusters(clusterQueryRef.current);
            if (selectedClusterIdRef.current) {
              void fetchClusterDetail(selectedClusterIdRef.current);
            }
          }
          sseRefreshTimerRef.current = null;
        }, 350);
      },
    });
    return () => {
      if (sseRefreshTimerRef.current !== null) {
        window.clearTimeout(sseRefreshTimerRef.current);
      }
      unsubscribe();
    };
  }, [
    authAllowed,
    fetchAlertDeliveriesCount,
    fetchArchives,
    fetchArticles,
    fetchClusterDetail,
    fetchClusters,
    fetchCoreData,
  ]);

  const sourceMaps = useMemo(() => {
    const byId = new Map<string, SourceRecord>();
    const byDomain = new Map<string, SourceRecord>();
    for (const src of sources) {
      byId.set(src.id, src);
      byDomain.set(normalizeDomain(src.domain), src);
    }
    return { byId, byDomain };
  }, [sources]);

  const feedCategoryMaps = useMemo(() => {
    const byFeedId = new Map<string, string>();
    const bySourceId = new Map<string, Set<string>>();
    for (const feed of feeds) {
      const cat = feed.category.trim().toLowerCase();
      if (!cat) continue;
      byFeedId.set(feed.id, cat);
      let set = bySourceId.get(feed.source_id);
      if (!set) {
        set = new Set<string>();
        bySourceId.set(feed.source_id, set);
      }
      set.add(cat);
    }
    return { byFeedId, bySourceId };
  }, [feeds]);

  const filteredArticles = useMemo(() => {
    if (activeCategory === 'All') return articles;
    const target = activeCategory.toLowerCase();
    return articles.filter((article) => {
      if (article.category && article.category.trim().toLowerCase() === target) {
        return true;
      }
      if (article.feed_id) {
        const feedCat = feedCategoryMaps.byFeedId.get(article.feed_id);
        if (feedCat) return feedCat === target;
      }
      const parsedCats = parseArticleCategories(article.categories_json);
      if (parsedCats.length > 0 && parsedCats.includes(target)) {
        return true;
      }
      const sourceCats = feedCategoryMaps.bySourceId.get(article.source_id);
      return sourceCats ? sourceCats.has(target) : false;
    });
  }, [activeCategory, articles, feedCategoryMaps]);

  const handleOpenCluster = (clusterId: string) => {
    setSelectedClusterId(clusterId);
    setClusterDetail(null);
    setClusterDetailError(null);
    void fetchClusterDetail(clusterId);
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const handleBackToFeed = () => {
    setSelectedClusterId(null);
    setClusterDetail(null);
    setClusterDetailError(null);
  };

  const handleTabChange = (tab: TabKey) => {
    setActiveTab(tab);
    if (tab !== 'feed') {
      handleBackToFeed();
    }
    if (tab === 'archives') {
      void fetchArchives();
    }
    if (tab === 'alerts') {
      void fetchAlertDeliveriesCount();
      setAlertsRefreshKey((prev) => prev + 1);
    }
  };

  const handleLogin = async (evt: FormEvent) => {
    evt.preventDefault();
    if (!loginUsername.trim() || !loginPassword) {
      setAuthError('Enter both username and password.');
      return;
    }
    if (loginRequiresTOTP && !loginTOTPCode.trim()) {
      setAuthError('Enter your 6-digit authenticator code.');
      return;
    }
    setLoggingIn(true);
    setAuthError(null);
    try {
      const status = await loginAuth(
        loginUsername.trim(),
        loginPassword,
        loginRequiresTOTP ? loginTOTPCode.trim() : undefined,
      );
      setLoginPassword('');
      setLoginTOTPCode('');
      setLoginRequiresTOTP(false);
      setAuthStatus(status);
    } catch (err) {
      if (
        err instanceof APIError &&
        err.data &&
        typeof err.data === 'object' &&
        (err.data as { totp_required?: unknown }).totp_required === true
      ) {
        setLoginRequiresTOTP(true);
        setAuthError('Two-factor authentication code required.');
      } else {
        setAuthError(formatError(err));
      }
    } finally {
      setLoggingIn(false);
    }
  };

  const handleSessionLoggedOut = useCallback(() => {
    setReaderTarget(null);
    setSelectedClusterId(null);
    setClusterDetail(null);
    setNotice(null);
    setActiveTab('feed');
    setLoginPassword('');
    setLoginTOTPCode('');
    setLoginRequiresTOTP(false);
    void checkAuthStatus();
  }, [checkAuthStatus]);

  const handleHeaderLogout = async () => {
    try {
      await logoutAuth();
      handleSessionLoggedOut();
    } catch (err) {
      setNotice({ tone: 'error', text: `Logout failed: ${formatError(err)}` });
    }
  };

  const applyArticleState = useCallback((state: ArticleStateResponse) => {
    setArticles((prev) =>
      prev.map((item) =>
        item.id === state.article_id
          ? { ...item, is_read: state.is_read, is_starred: state.is_starred }
          : item,
      ),
    );
    setClusterDetail((prev) => {
      if (!prev) return prev;
      const patch = (item: EnrichedArticle): EnrichedArticle =>
        item.id === state.article_id
          ? { ...item, is_read: state.is_read, is_starred: state.is_starred }
          : item;
      return {
        ...prev,
        articles: asArray(prev.articles).map(patch),
        wire_reprints: asArray(prev.wire_reprints).map(patch),
        buckets: {
          left: asArray(prev.buckets?.left).map(patch),
          lean_left: asArray(prev.buckets?.lean_left).map(patch),
          center: asArray(prev.buckets?.center).map(patch),
          lean_right: asArray(prev.buckets?.lean_right).map(patch),
          right: asArray(prev.buckets?.right).map(patch),
          unknown: asArray(prev.buckets?.unknown).map(patch),
        },
      };
    });
    setReaderTarget((prev) =>
      prev && prev.articleId === state.article_id
        ? { ...prev, isRead: state.is_read, isStarred: state.is_starred }
        : prev,
    );
  }, []);

  const toggleArticleReadById = useCallback(
    async (articleId: string, nextRead: boolean) => {
      setStateBusyIds((prev) => ({ ...prev, [articleId]: true }));
      try {
        const updated = await updateArticleState(articleId, { is_read: nextRead });
        applyArticleState(updated);
      } catch (err) {
        if (handleUnauthorized(err)) return;
        setNotice({ tone: 'error', text: `Could not update read state: ${formatError(err)}` });
      } finally {
        setStateBusyIds((prev) => ({ ...prev, [articleId]: false }));
      }
    },
    [applyArticleState, handleUnauthorized],
  );

  const toggleArticleStarById = useCallback(
    async (articleId: string, nextStarred: boolean) => {
      setStateBusyIds((prev) => ({ ...prev, [articleId]: true }));
      try {
        const updated = await updateArticleState(articleId, { is_starred: nextStarred });
        applyArticleState(updated);
      } catch (err) {
        if (handleUnauthorized(err)) return;
        setNotice({ tone: 'error', text: `Could not update star state: ${formatError(err)}` });
      } finally {
        setStateBusyIds((prev) => ({ ...prev, [articleId]: false }));
      }
    },
    [applyArticleState, handleUnauthorized],
  );

  const handleQuickArchiveById = useCallback(
    async (articleId: string, headline: string) => {
      setArchivingIds((prev) => ({ ...prev, [articleId]: true }));
      setNotice(null);
      try {
        const record = await createArchive(articleId, 'markdown');
        setArchives((prev) => {
          const rest = prev.filter((item) => item.id !== record.id);
          return [record, ...rest];
        });
        if (record.status === 'failed' && record.error_message) {
          setNotice({ tone: 'error', text: `Archive failed: ${record.error_message}` });
        } else {
          setNotice({
            tone: 'success',
            text: `Archived Markdown snapshot for "${headline}". Open Reader for PDF/Both.`,
          });
        }
      } catch (err) {
        if (handleUnauthorized(err)) return;
        setNotice({ tone: 'error', text: `Archive failed: ${formatError(err)}` });
      } finally {
        setArchivingIds((prev) => ({ ...prev, [articleId]: false }));
      }
    },
    [handleUnauthorized],
  );

  const handleArchiveCreated = useCallback((record: ArchiveRecord) => {
    setArchives((prev) => {
      const rest = prev.filter((item) => item.id !== record.id);
      return [record, ...rest];
    });
  }, []);

  const handleArchiveDeleted = useCallback((archiveId: string) => {
    setArchives((prev) => prev.filter((item) => item.id !== archiveId));
  }, []);

  const handleOpenArticleReader = (
    article: ArticleRecord,
    source?: SourceRecord,
  ) => {
    setReaderTarget({
      articleId: article.id,
      headline: article.headline,
      sourceName: article.source_name || source?.display_name || article.source_domain,
      sourceDomain: article.source_domain,
      lean: source?.lean,
      factuality: source?.factuality,
      canonicalUrl: article.canonical_url,
      publishedAt: article.published_at,
      isRead: article.is_read,
      isStarred: article.is_starred,
    });
  };

  const handleOpenEnrichedReader = (article: EnrichedArticle) => {
    setReaderTarget({
      articleId: article.id,
      headline: article.headline,
      sourceName: article.source_name || article.source_domain,
      sourceDomain: article.source_domain,
      lean: article.lean,
      factuality: article.factuality,
      canonicalUrl: article.canonical_url,
      publishedAt: article.published_at,
      isRead: article.is_read,
      isStarred: article.is_starred,
    });
  };

  const handleCategoryChange = (category: string) => {
    setActiveCategory(category);
    if (selectedClusterId) {
      handleBackToFeed();
    }
  };

  const handleSearchSubmit = (evt: FormEvent) => {
    evt.preventDefault();
    setSearchQuery(searchDraft);
    const nextQuery: ClusterQuery = {
      ...clusterQuery,
      q: searchDraft.trim() || undefined,
    };
    void fetchClusters(nextQuery);
    void fetchArticles(searchDraft);
  };

  const handleRecompute = async () => {
    setRecomputing(true);
    setNotice(null);
    try {
      const result = await recomputeClusters();
      setNotice({
        tone: 'success',
        text: `Recomputed clusters: ${result.clustered} newly clustered, ${result.recomputed} recomputed.`,
      });
      await Promise.all([
        fetchCoreData(),
        fetchClusters(clusterQueryRef.current),
        selectedClusterIdRef.current
          ? fetchClusterDetail(selectedClusterIdRef.current)
          : Promise.resolve(),
      ]);
    } catch (err) {
      setNotice({ tone: 'error', text: `Recompute failed: ${formatError(err)}` });
    } finally {
      setRecomputing(false);
    }
  };

  const handleOpenSettings = () => {
    setSettingsError(null);
    setSettingsOpen(true);
    void fetchSettingsData(true);
  };

  const handleSaveSettings = async (next: AppSettings): Promise<boolean> => {
    setSavingSettings(true);
    setSettingsError(null);
    try {
      const saved = await updateSettings(next);
      setSettings(saved);
      setNotice({
        tone: 'success',
        text: `Updated blindspot settings (min ${saved.blindspot_min_sources} sources, ${formatPercent(saved.blindspot_low_pct)} / ${formatPercent(saved.blindspot_high_pct)}).`,
      });
      await Promise.all([
        fetchClusters(clusterQueryRef.current),
        selectedClusterIdRef.current
          ? fetchClusterDetail(selectedClusterIdRef.current)
          : Promise.resolve(),
      ]);
      return true;
    } catch (err) {
      setSettingsError(`Could not save settings: ${formatError(err)}`);
      return false;
    } finally {
      setSavingSettings(false);
    }
  };

  const handleAddFeed = async (evt: FormEvent) => {
    evt.preventDefault();
    if (!feedName.trim() || !feedURL.trim()) {
      setNotice({ tone: 'error', text: 'Enter both a feed name and URL.' });
      return;
    }
    const interval = Number(feedInterval);
    setAddingFeed(true);
    setNotice(null);
    try {
      const created = await createFeed({
        name: feedName.trim(),
        url: feedURL.trim(),
        category: feedCategory,
        source_id: feedSourceID.trim() || undefined,
        poll_interval_seconds:
          Number.isFinite(interval) && interval > 0 ? Math.round(interval) : undefined,
      });
      setFeedName('');
      setFeedURL('');
      setFeedSourceID('');
      setNotice({ tone: 'success', text: `Added feed "${created.name}".` });
      await fetchCoreData();
    } catch (err) {
      setNotice({ tone: 'error', text: `Could not add feed: ${formatError(err)}` });
    } finally {
      setAddingFeed(false);
    }
  };

  const handlePollNow = async (feed: FeedRecord) => {
    setPollingIds((prev) => ({ ...prev, [feed.id]: true }));
    setNotice(null);
    try {
      const result = await pollFeed(feed.id);
      setPollResults((prev) => ({ ...prev, [feed.id]: result }));
      if (result.error) {
        setNotice({ tone: 'error', text: `Poll error for ${feed.name}: ${result.error}` });
      } else if (result.not_modified) {
        setNotice({
          tone: 'success',
          text: `${feed.name}: ${result.http_status || 304} Not Modified.`,
        });
      } else {
        setNotice({
          tone: 'success',
          text: `${feed.name}: HTTP ${result.http_status} — ${result.items_seen} seen, ${result.items_inserted} inserted.`,
        });
      }
      await Promise.all([
        fetchCoreData(),
        fetchArticles(searchQueryRef.current),
        fetchClusters(clusterQueryRef.current),
      ]);
    } catch (err) {
      setNotice({ tone: 'error', text: `Poll failed for ${feed.name}: ${formatError(err)}` });
    } finally {
      setPollingIds((prev) => ({ ...prev, [feed.id]: false }));
    }
  };

  const handleToggleFeed = async (feed: FeedRecord) => {
    setNotice(null);
    try {
      await updateFeed(feed.id, { enabled: !feed.enabled });
      await fetchCoreData();
    } catch (err) {
      setNotice({ tone: 'error', text: `Update failed: ${formatError(err)}` });
    }
  };

  const handleDeleteFeed = async (feed: FeedRecord) => {
    setNotice(null);
    try {
      await deleteFeed(feed.id);
      setConfirmDeleteFeedId(null);
      setNotice({ tone: 'success', text: `Deleted feed "${feed.name}".` });
      await Promise.all([
        fetchCoreData(),
        fetchArticles(searchQueryRef.current),
        fetchClusters(clusterQueryRef.current),
      ]);
    } catch (err) {
      setNotice({ tone: 'error', text: `Delete failed: ${formatError(err)}` });
    }
  };

  const handleOPMLFileChange = async (evt: ChangeEvent<HTMLInputElement>) => {
    const file = evt.target.files?.[0];
    evt.target.value = '';
    if (!file) return;
    setImportingOPML(true);
    setNotice(null);
    try {
      const xmlText = await file.text();
      const result = await importOPML(xmlText);
      const errCount = asArray(result.errors).length;
      const summary = `OPML import finished: ${result.imported} imported, ${result.skipped} skipped${errCount > 0 ? `, ${errCount} errors` : ''}.`;
      setNotice({ tone: errCount > 0 ? 'error' : 'success', text: summary });
      await fetchCoreData();
    } catch (err) {
      setNotice({ tone: 'error', text: `OPML import failed: ${formatError(err)}` });
    } finally {
      setImportingOPML(false);
    }
  };

  const openOverrideEditor = (source: SourceRecord) => {
    if (editingSourceId === source.id) {
      setEditingSourceId(null);
      return;
    }
    setEditingSourceId(source.id);
    setOverrideDraft({
      lean: normalizeLean(source.lean),
      factuality:
        source.factuality !== null && source.factuality !== undefined
          ? String(source.factuality)
          : '',
      ownership: source.ownership ?? '',
      funding_type: source.funding_type ?? '',
      is_wire_service: source.is_wire_service,
      notes: '',
    });
  };

  const handleSaveOverride = async (source: SourceRecord) => {
    setSavingOverride(true);
    setNotice(null);
    try {
      const payload: SourceOverrideInput = {
        lean: overrideDraft.lean || undefined,
        ownership: overrideDraft.ownership.trim() || undefined,
        funding_type: overrideDraft.funding_type.trim() || undefined,
        is_wire_service: overrideDraft.is_wire_service,
        notes: overrideDraft.notes.trim() || undefined,
      };
      if (overrideDraft.factuality.trim() !== '') {
        const parsedFact = Number(overrideDraft.factuality.trim());
        if (!Number.isFinite(parsedFact) || parsedFact < 0 || parsedFact > 1) {
          setNotice({ tone: 'error', text: 'Factuality must be a number between 0 and 1.' });
          setSavingOverride(false);
          return;
        }
        payload.factuality = parsedFact;
      }
      await putSourceOverride(source.id, payload);
      setEditingSourceId(null);
      setNotice({ tone: 'success', text: `Saved override for ${source.display_name}.` });
      await Promise.all([fetchCoreData(), fetchClusters(clusterQueryRef.current)]);
    } catch (err) {
      setNotice({ tone: 'error', text: `Override failed: ${formatError(err)}` });
    } finally {
      setSavingOverride(false);
    }
  };

  const handleClearOverride = async (source: SourceRecord) => {
    setSavingOverride(true);
    setNotice(null);
    try {
      await deleteSourceOverride(source.id);
      setEditingSourceId(null);
      setNotice({ tone: 'success', text: `Cleared override for ${source.display_name}.` });
      await Promise.all([fetchCoreData(), fetchClusters(clusterQueryRef.current)]);
    } catch (err) {
      setNotice({ tone: 'error', text: `Clear override failed: ${formatError(err)}` });
    } finally {
      setSavingOverride(false);
    }
  };

  const handleTogglePack = async (pack: RatingPackRecord) => {
    setSavingPackIds((prev) => ({ ...prev, [pack.id]: true }));
    setNotice(null);
    try {
      await updateRatingPack(pack.id, { enabled: !pack.enabled });
      await Promise.all([fetchCoreData(), fetchClusters(clusterQueryRef.current)]);
    } catch (err) {
      setNotice({ tone: 'error', text: `Pack update failed: ${formatError(err)}` });
    } finally {
      setSavingPackIds((prev) => ({ ...prev, [pack.id]: false }));
    }
  };

  const handleSavePackPriority = async (pack: RatingPackRecord) => {
    const raw = priorityDrafts[pack.id] ?? String(pack.priority);
    const priority = Number(raw);
    if (!Number.isInteger(priority)) {
      setNotice({ tone: 'error', text: 'Priority must be an integer.' });
      return;
    }
    setSavingPackIds((prev) => ({ ...prev, [pack.id]: true }));
    setNotice(null);
    try {
      await updateRatingPack(pack.id, { priority });
      setNotice({ tone: 'success', text: `Updated priority for ${pack.name} to ${priority}.` });
      await Promise.all([fetchCoreData(), fetchClusters(clusterQueryRef.current)]);
    } catch (err) {
      setNotice({ tone: 'error', text: `Priority update failed: ${formatError(err)}` });
    } finally {
      setSavingPackIds((prev) => ({ ...prev, [pack.id]: false }));
    }
  };

  const handleDeletePack = async (pack: RatingPackRecord) => {
    setSavingPackIds((prev) => ({ ...prev, [pack.id]: true }));
    setNotice(null);
    try {
      await deleteRatingPack(pack.id);
      setConfirmDeletePackId(null);
      setNotice({ tone: 'success', text: `Deleted rating pack "${pack.name}".` });
      await Promise.all([fetchCoreData(), fetchClusters(clusterQueryRef.current)]);
    } catch (err) {
      setNotice({ tone: 'error', text: `Delete pack failed: ${formatError(err)}` });
    } finally {
      setSavingPackIds((prev) => ({ ...prev, [pack.id]: false }));
    }
  };

  const sseLabel =
    sseStatus === 'live'
      ? 'SSE Live'
      : sseStatus === 'connecting'
        ? 'SSE Connecting'
        : 'SSE Offline';

  const feedTabCount = feedView === 'clusters' ? clusters.length : filteredArticles.length;

  if (authLoading) {
    return (
      <div className="auth-gate">
        <div className="auth-card">
          <div className="brand">
            <div className="brand-mark">
              <BrandIcon />
            </div>
            <div>
              <h1 className="brand-title">Newspaparr</h1>
              <p className="brand-subtitle">Checking authentication…</p>
            </div>
          </div>
        </div>
      </div>
    );
  }

  if (authStatus === null) {
    return (
      <div className="auth-gate">
        <div className="auth-card">
          <div className="brand">
            <div className="brand-mark">
              <BrandIcon />
            </div>
            <div>
              <h1 className="brand-title">Newspaparr</h1>
              <p className="brand-subtitle">Self-Hosted News Intelligence</p>
            </div>
          </div>
          <div className="notice-banner error" role="alert">
            <span>Unable to verify auth status: {authError || 'Unknown error'}</span>
          </div>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => void checkAuthStatus()}
          >
            Retry
          </button>
        </div>
      </div>
    );
  }

  if (authStatus.auth_required && !authStatus.authenticated) {
    return (
      <div className="auth-gate">
        <div className="auth-card">
          <div className="brand">
            <div className="brand-mark">
              <BrandIcon />
            </div>
            <div>
              <h1 className="brand-title">Newspaparr</h1>
              <p className="brand-subtitle">Sign in to continue</p>
            </div>
          </div>

          {authError && (
            <div className="notice-banner error" role="alert">
              <span>{authError}</span>
            </div>
          )}

          <form className="auth-form" onSubmit={(evt) => void handleLogin(evt)}>
            <div className="field">
              <label htmlFor="login-username">Username</label>
              <input
                id="login-username"
                type="text"
                autoComplete="username"
                value={loginUsername}
                onChange={(evt) => setLoginUsername(evt.target.value)}
                required
              />
            </div>

            <div className="field">
              <label htmlFor="login-password">Password</label>
              <input
                id="login-password"
                type="password"
                autoComplete="current-password"
                value={loginPassword}
                onChange={(evt) => setLoginPassword(evt.target.value)}
                required
              />
            </div>

            {loginRequiresTOTP && (
              <div className="field">
                <label htmlFor="login-totp">Authenticator Code (6 digits)</label>
                <input
                  id="login-totp"
                  type="text"
                  inputMode="numeric"
                  pattern="[0-9]{6}"
                  maxLength={6}
                  autoComplete="one-time-code"
                  placeholder="123456"
                  className="mono"
                  value={loginTOTPCode}
                  onChange={(evt) => setLoginTOTPCode(evt.target.value)}
                  autoFocus
                  required
                />
              </div>
            )}

            <button type="submit" className="btn btn-primary" disabled={loggingIn}>
              {loggingIn ? 'Signing in…' : 'Sign In'}
            </button>
          </form>

          {authStatus.oidc_enabled && (
            <div className="auth-sso-section">
              <div className="auth-divider">
                <span>or</span>
              </div>
              <a className="btn auth-sso-link" href="/api/v1/auth/oidc/login">
                Sign in with SSO
              </a>
            </div>
          )}
        </div>
      </div>
    );
  }

  return (
    <div className="app-shell">
      <header className="site-header">
        <div className="header-inner">
          <div className="masthead-row">
            <div className="brand">
              <div className="brand-mark">
                <BrandIcon />
              </div>
              <div>
                <h1 className="brand-title">Newspaparr</h1>
                <p className="brand-subtitle">Self-Hosted News Intelligence</p>
              </div>
            </div>

            <div className="header-status">
              {health && (
                <div className="stat-strip" title={`Schema v${health.schema_version}`}>
                  <span>
                    <strong>{health.counts.clusters}</strong> stories
                  </span>
                  <span>
                    <strong>{health.counts.sources}</strong> sources
                  </span>
                  <span>
                    <strong>{health.counts.feeds}</strong> feeds
                  </span>
                  <span>
                    <strong>{health.counts.articles}</strong> articles
                  </span>
                </div>
              )}
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={handleOpenSettings}
              >
                Blindspot Settings
              </button>
              {authStatus.mode === 'session' && (
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={() => void handleHeaderLogout()}
                >
                  Log Out
                </button>
              )}
              <div
                className={`sse-pill ${sseStatus}`}
                title={lastEventLabel ? `Last event: ${lastEventLabel}` : 'Waiting for events'}
              >
                <span className="sse-dot" aria-hidden="true" />
                <span>{sseLabel}</span>
              </div>
            </div>
          </div>

          <div className="category-row" role="group" aria-label="Category filters">
            {CATEGORIES.map((category) => (
              <button
                key={category}
                type="button"
                className={`category-pill${activeCategory === category ? ' active' : ''}`}
                aria-pressed={activeCategory === category}
                onClick={() => handleCategoryChange(category)}
              >
                {category}
              </button>
            ))}
          </div>

          <nav className="tab-nav" aria-label="Primary views">
            <button
              type="button"
              className={`tab-button${activeTab === 'feed' ? ' active' : ''}`}
              onClick={() => handleTabChange('feed')}
            >
              Feed
              <span className="tab-count">{feedTabCount}</span>
            </button>
            <button
              type="button"
              className={`tab-button${activeTab === 'sources' ? ' active' : ''}`}
              onClick={() => handleTabChange('sources')}
            >
              Sources &amp; Feeds
              <span className="tab-count">{feeds.length}</span>
            </button>
            <button
              type="button"
              className={`tab-button${activeTab === 'adapters' ? ' active' : ''}`}
              onClick={() => handleTabChange('adapters')}
            >
              Adapters &amp; Packs
              <span className="tab-count">{adapters.length + ratingPacks.length}</span>
            </button>
            <button
              type="button"
              className={`tab-button${activeTab === 'alerts' ? ' active' : ''}`}
              onClick={() => handleTabChange('alerts')}
            >
              Alerts
              <span className="tab-count">{alertDeliveriesCount}</span>
            </button>
            <button
              type="button"
              className={`tab-button${activeTab === 'archives' ? ' active' : ''}`}
              onClick={() => handleTabChange('archives')}
            >
              Archives
              <span className="tab-count">{archives.length}</span>
            </button>
            <button
              type="button"
              className={`tab-button${activeTab === 'security' ? ' active' : ''}`}
              onClick={() => handleTabChange('security')}
            >
              Vault &amp; Security
            </button>
          </nav>
        </div>
      </header>

      <main className="main-content">
        {notice && (
          <div className={`notice-banner ${notice.tone === 'info' ? '' : notice.tone}`} role="status">
            <span>{notice.text}</span>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => setNotice(null)}
            >
              Dismiss
            </button>
          </div>
        )}

        {activeTab === 'feed' && selectedClusterId && (
          <BiasComparisonView
            key={selectedClusterId}
            detail={clusterDetail}
            loading={loadingClusterDetail}
            error={clusterDetailError}
            settings={settings}
            onBack={handleBackToFeed}
            onRefresh={() => void fetchClusterDetail(selectedClusterId)}
            onOpenReader={handleOpenEnrichedReader}
            onToggleRead={(article) =>
              void toggleArticleReadById(article.id, !article.is_read)
            }
            onToggleStar={(article) =>
              void toggleArticleStarById(article.id, !article.is_starred)
            }
            onQuickArchive={(article) =>
              void handleQuickArchiveById(article.id, article.headline)
            }
            stateBusyIds={stateBusyIds}
            archivingIds={archivingIds}
          />
        )}

        {activeTab === 'feed' && !selectedClusterId && (
          <>
            <div className="feed-controls-top">
              <div className="segmented-toggle" role="group" aria-label="Feed display mode">
                <button
                  type="button"
                  className={`segmented-btn${feedView === 'clusters' ? ' active' : ''}`}
                  aria-pressed={feedView === 'clusters'}
                  onClick={() => setFeedView('clusters')}
                >
                  Trending Stories
                  <span className="segmented-count">{clusters.length}</span>
                </button>
                <button
                  type="button"
                  className={`segmented-btn${feedView === 'articles' ? ' active' : ''}`}
                  aria-pressed={feedView === 'articles'}
                  onClick={() => setFeedView('articles')}
                >
                  All Articles
                  <span className="segmented-count">{filteredArticles.length}</span>
                </button>
              </div>

              <div className="btn-group">
                {feedView === 'clusters' && (
                  <button
                    type="button"
                    className={`btn${filtersOpen || activeFilterCount > 0 ? ' btn-accent-outline' : ''}`}
                    aria-expanded={filtersOpen}
                    onClick={() => setFiltersOpen((prev) => !prev)}
                  >
                    Filters{activeFilterCount > 0 ? ` (${activeFilterCount})` : ''} {filtersOpen ? '▴' : '▾'}
                  </button>
                )}
                <button
                  type="button"
                  className="btn"
                  disabled={recomputing}
                  onClick={() => void handleRecompute()}
                >
                  {recomputing ? 'Recomputing…' : 'Recompute'}
                </button>
                <button
                  type="button"
                  className="btn btn-ghost"
                  onClick={() =>
                    void (feedView === 'clusters'
                      ? fetchClusters(clusterQuery)
                      : fetchArticles(searchQuery))
                  }
                >
                  Refresh
                </button>
              </div>
            </div>

            <form className="search-bar" onSubmit={handleSearchSubmit}>
              <div className="search-input-wrap">
                <input
                  type="search"
                  className="search-input"
                  placeholder={
                    feedView === 'clusters'
                      ? 'Search story clusters and headlines (FTS5)…'
                      : 'Search ingested headlines and leads (FTS5)…'
                  }
                  value={searchDraft}
                  onChange={(evt) => setSearchDraft(evt.target.value)}
                  aria-label={feedView === 'clusters' ? 'Search stories' : 'Search articles'}
                />
                {searchDraft && (
                  <button
                    type="button"
                    className="search-clear"
                    onClick={() => {
                      setSearchDraft('');
                      setSearchQuery('');
                    }}
                  >
                    Clear
                  </button>
                )}
              </div>
              <button type="submit" className="btn btn-primary">
                Search
              </button>
              <span className="result-meta">
                {feedView === 'clusters'
                  ? loadingClusters
                    ? 'Loading…'
                    : `${clusters.length} stor${clusters.length === 1 ? 'y' : 'ies'}${
                        activeCategory !== 'All' ? ` in ${activeCategory}` : ''
                      }`
                  : loadingArticles
                    ? 'Loading…'
                    : `${filteredArticles.length} article${filteredArticles.length === 1 ? '' : 's'}${
                        activeCategory !== 'All' ? ` in ${activeCategory}` : ''
                      }`}
              </span>
            </form>

            {feedView === 'clusters' && filtersOpen && (
              <section className="panel filter-drawer" aria-label="Cluster filters">
                <div className="filter-drawer-grid">
                  <div className="field">
                    <span className="field-label">Time Window</span>
                    <div className="pill-group" role="group" aria-label="Time window">
                      {WINDOW_OPTIONS.map((opt) => (
                        <button
                          key={opt.value}
                          type="button"
                          className={`filter-pill${filters.window === opt.value ? ' active' : ''}`}
                          aria-pressed={filters.window === opt.value}
                          onClick={() => setFilters((prev) => ({ ...prev, window: opt.value }))}
                        >
                          {opt.label}
                        </button>
                      ))}
                    </div>
                  </div>

                  <div className="field">
                    <label htmlFor="flt-sort">Sort Order</label>
                    <select
                      id="flt-sort"
                      value={filters.sort}
                      onChange={(evt) =>
                        setFilters((prev) => ({
                          ...prev,
                          sort: evt.target.value as SortOption,
                        }))
                      }
                    >
                      {SORT_OPTIONS.map((opt) => (
                        <option key={opt.value} value={opt.value}>
                          {opt.label}
                        </option>
                      ))}
                    </select>
                  </div>

                  <div className="field">
                    <label htmlFor="flt-lean">Lean Bucket</label>
                    <select
                      id="flt-lean"
                      value={filters.lean}
                      onChange={(evt) =>
                        setFilters((prev) => ({
                          ...prev,
                          lean: evt.target.value as ClusterFilters['lean'],
                        }))
                      }
                    >
                      <option value="">All buckets</option>
                      {FILTER_LEAN_OPTIONS.map((opt) => (
                        <option key={opt} value={opt}>
                          {LEAN_LABELS[opt]}
                        </option>
                      ))}
                    </select>
                  </div>

                  <div className="field">
                    <label htmlFor="flt-factuality">
                      Min Factuality {filters.minFactuality > 0 ? `(${formatPercent(filters.minFactuality)})` : '(Any)'}
                    </label>
                    <select
                      id="flt-factuality"
                      value={String(filters.minFactuality)}
                      onChange={(evt) =>
                        setFilters((prev) => ({
                          ...prev,
                          minFactuality: Number(evt.target.value),
                        }))
                      }
                    >
                      {FACTUALITY_PRESETS.map((preset) => (
                        <option key={preset.value} value={String(preset.value)}>
                          {preset.label}
                        </option>
                      ))}
                    </select>
                  </div>

                  <div className="field">
                    <label htmlFor="flt-source">Source</label>
                    <select
                      id="flt-source"
                      value={filters.sourceId}
                      onChange={(evt) =>
                        setFilters((prev) => ({ ...prev, sourceId: evt.target.value }))
                      }
                    >
                      <option value="">All sources</option>
                      {sources.map((src) => (
                        <option key={src.id} value={src.id}>
                          {src.display_name}
                        </option>
                      ))}
                    </select>
                  </div>

                  <div className="field">
                    <span className="field-label">Blindspot</span>
                    <div className="pill-group" role="group" aria-label="Blindspot filter">
                      {(
                        [
                          { value: '', label: 'All' },
                          { value: 'any', label: 'Any' },
                          { value: 'left', label: 'Left' },
                          { value: 'right', label: 'Right' },
                        ] as { value: BlindspotFilter; label: string }[]
                      ).map((opt) => (
                        <button
                          key={opt.value || 'all'}
                          type="button"
                          className={`filter-pill${filters.blindspot === opt.value ? ' active' : ''}`}
                          aria-pressed={filters.blindspot === opt.value}
                          onClick={() =>
                            setFilters((prev) => ({ ...prev, blindspot: opt.value }))
                          }
                        >
                          {opt.label}
                        </button>
                      ))}
                    </div>
                  </div>
                </div>

                {activeFilterCount > 0 && (
                  <div className="filter-drawer-footer">
                    <span className="result-meta">
                      {activeFilterCount} active filter{activeFilterCount === 1 ? '' : 's'}
                    </span>
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      onClick={() => setFilters(DEFAULT_CLUSTER_FILTERS)}
                    >
                      Clear filters
                    </button>
                  </div>
                )}
              </section>
            )}

            {feedView === 'clusters' ? (
              loadingClusters && clusters.length === 0 ? (
                <div className="empty-state">
                  <h3>Loading trending stories…</h3>
                  <p>Fetching clustered coverage and political spectrum ratios.</p>
                </div>
              ) : clusters.length === 0 ? (
                <div className="empty-state">
                  <h3>No matching story clusters</h3>
                  <p>
                    {searchQuery || activeFilterCount > 0 || activeCategory !== 'All'
                      ? 'Adjust your filters, category, or search query to see more stories.'
                      : 'Click Recompute to cluster ingested articles, or poll feeds in Sources & Feeds.'}
                  </p>
                </div>
              ) : (
                <section className="cluster-list" aria-label="Trending story clusters">
                  {clusters.map((cluster) => (
                    <ClusterCard
                      key={cluster.id}
                      cluster={cluster}
                      onCompare={handleOpenCluster}
                    />
                  ))}
                </section>
              )
            ) : loadingArticles && articles.length === 0 ? (
              <div className="empty-state">
                <h3>Loading articles…</h3>
                <p>Fetching latest items from SQLite FTS5 index.</p>
              </div>
            ) : filteredArticles.length === 0 ? (
              <div className="empty-state">
                <h3>No matching articles</h3>
                <p>
                  {searchQuery
                    ? 'Try another search query or clear the filter.'
                    : activeCategory !== 'All'
                      ? `No articles matched the ${activeCategory} category. Select All or poll a feed.`
                      : 'Add or poll an RSS feed in Sources & Feeds to begin ingesting stories.'}
                </p>
              </div>
            ) : (
              <section className="article-list" aria-label="Ingested articles">
                {filteredArticles.map((article) => {
                  const source =
                    sourceMaps.byId.get(article.source_id) ??
                    sourceMaps.byDomain.get(normalizeDomain(article.source_domain));
                  const lean = normalizeLean(source?.lean);
                  const factualityLabel = formatFactuality(source?.factuality);
                  const articleURL = safeExternalURL(article.canonical_url);
                  const imageURL = safeExternalURL(article.image_url);
                  const outletLabel =
                    article.source_name || source?.display_name || article.source_domain;
                  const isRead = Boolean(article.is_read);
                  const isStarred = Boolean(article.is_starred);
                  const isStateBusy = Boolean(stateBusyIds[article.id]);
                  const isArchiving = Boolean(archivingIds[article.id]);

                  return (
                    <article
                      key={article.id}
                      className={`article-card${imageURL ? '' : ' no-image'}${
                        isRead ? ' is-read' : ''
                      }`}
                    >
                      <div>
                        <div className="article-meta-row">
                          <span className="outlet-name">{outletLabel}</span>
                          <span
                            className={`spectrum-badge ${lean}`}
                            title={
                              source?.field_sources?.lean
                                ? `Lean source: ${source.field_sources.lean}`
                                : 'Lean rating'
                            }
                          >
                            {LEAN_LABELS[lean]}
                          </span>
                          {factualityLabel && (
                            <span
                              className="chip factuality"
                              title={`Factuality score: ${source?.factuality}`}
                            >
                              Factuality {factualityLabel}
                            </span>
                          )}
                          {(source?.is_wire_service || article.is_wire_reprint) && (
                            <span className="chip wire">
                              {article.is_wire_reprint ? 'Wire Reprint' : 'Wire Service'}
                            </span>
                          )}
                          {article.paywall_hint && (
                            <span className="chip paywall">Paywall</span>
                          )}
                          <span className="meta-sep">•</span>
                          <time
                            dateTime={formatExactTime(article.published_at)}
                            title={formatExactTime(article.published_at)}
                          >
                            {formatRelativeTime(article.published_at)}
                          </time>
                        </div>

                        <h2 className="article-headline">
                          <button
                            type="button"
                            className="headline-reader-btn"
                            onClick={() => handleOpenArticleReader(article, source)}
                          >
                            {article.headline}
                          </button>
                        </h2>

                        {article.lead_text && (
                          <p className="article-lead">{article.lead_text}</p>
                        )}

                        <div className="article-footer-row">
                          <span className="mono">{normalizeDomain(article.source_domain)}</span>
                          {article.byline && (
                            <>
                              <span className="meta-sep">•</span>
                              <span>By {article.byline}</span>
                            </>
                          )}
                          {articleURL && (
                            <>
                              <span className="meta-sep">•</span>
                              <a
                                href={articleURL}
                                target="_blank"
                                rel="noopener noreferrer"
                                className="external-link"
                              >
                                Open ↗
                              </a>
                            </>
                          )}
                        </div>

                        <div className="card-actions article-card-actions">
                          <button
                            type="button"
                            className="btn btn-sm btn-accent-outline"
                            onClick={() => handleOpenArticleReader(article, source)}
                          >
                            Read
                          </button>
                          <button
                            type="button"
                            className={`btn btn-sm${
                              isStarred ? ' btn-active-star' : ' btn-ghost'
                            }`}
                            disabled={isStateBusy}
                            aria-pressed={isStarred}
                            onClick={() => void toggleArticleStarById(article.id, !isStarred)}
                          >
                            {isStarred ? '★' : '☆'} Star
                          </button>
                          <button
                            type="button"
                            className={`btn btn-sm${
                              isRead ? ' btn-active-read' : ' btn-ghost'
                            }`}
                            disabled={isStateBusy}
                            aria-pressed={isRead}
                            onClick={() => void toggleArticleReadById(article.id, !isRead)}
                          >
                            ✓ Read
                          </button>
                          <button
                            type="button"
                            className="btn btn-sm btn-ghost"
                            disabled={isArchiving}
                            title="Archive Markdown snapshot (open Reader for PDF/Both)"
                            onClick={() =>
                              void handleQuickArchiveById(article.id, article.headline)
                            }
                          >
                            {isArchiving ? 'Archiving…' : 'Archive'}
                          </button>
                        </div>
                      </div>

                      {imageURL && (
                        <ArticleThumbnail src={imageURL} alt={article.headline} />
                      )}
                    </article>
                  );
                })}
              </section>
            )}
          </>
        )}

        {activeTab === 'sources' && (
          <>
            <section className="panel">
              <div className="panel-header">
                <div>
                  <h2 className="panel-title">Add RSS Feed</h2>
                  <p className="panel-subtitle">
                    New feeds inherit matching YAML adapter rules by domain automatically.
                  </p>
                </div>
                <div className="btn-group">
                  <input
                    ref={opmlInputRef}
                    type="file"
                    accept=".opml,.xml,text/xml,application/xml"
                    className="file-input-hidden"
                    onChange={(evt) => void handleOPMLFileChange(evt)}
                  />
                  <button
                    type="button"
                    className="btn"
                    disabled={importingOPML}
                    onClick={() => opmlInputRef.current?.click()}
                  >
                    {importingOPML ? 'Importing…' : 'Import OPML'}
                  </button>
                  <a
                    href={getOPMLExportURL()}
                    download="newspaparr-feeds.opml"
                    className="btn"
                  >
                    Export OPML
                  </a>
                </div>
              </div>
              <div className="panel-body">
                <form className="form-grid" onSubmit={(evt) => void handleAddFeed(evt)}>
                  <div className="field">
                    <label htmlFor="feed-name">Feed Name</label>
                    <input
                      id="feed-name"
                      type="text"
                      placeholder="AP Top News"
                      value={feedName}
                      onChange={(evt) => setFeedName(evt.target.value)}
                      required
                    />
                  </div>
                  <div className="field field-wide">
                    <label htmlFor="feed-url">RSS / Atom URL</label>
                    <input
                      id="feed-url"
                      type="url"
                      placeholder="https://example.org/rss.xml"
                      value={feedURL}
                      onChange={(evt) => setFeedURL(evt.target.value)}
                      required
                    />
                  </div>
                  <div className="field">
                    <label htmlFor="feed-category">Category</label>
                    <select
                      id="feed-category"
                      value={feedCategory}
                      onChange={(evt) => setFeedCategory(evt.target.value)}
                    >
                      {FEED_CATEGORY_OPTIONS.map((cat) => (
                        <option key={cat} value={cat}>
                          {cat.charAt(0).toUpperCase() + cat.slice(1)}
                        </option>
                      ))}
                    </select>
                  </div>
                  <div className="field">
                    <label htmlFor="feed-interval">Poll Interval (sec)</label>
                    <input
                      id="feed-interval"
                      type="number"
                      min={60}
                      step={60}
                      value={feedInterval}
                      onChange={(evt) => setFeedInterval(evt.target.value)}
                    />
                  </div>
                  <div className="field">
                    <label htmlFor="feed-source-id">Source ID (optional)</label>
                    <input
                      id="feed-source-id"
                      type="text"
                      placeholder="auto-match"
                      value={feedSourceID}
                      onChange={(evt) => setFeedSourceID(evt.target.value)}
                    />
                  </div>
                  <div>
                    <button type="submit" className="btn btn-primary" disabled={addingFeed}>
                      {addingFeed ? 'Adding…' : 'Add Feed'}
                    </button>
                  </div>
                </form>
              </div>
            </section>

            <section className="panel">
              <div className="panel-header">
                <div>
                  <h2 className="panel-title">Subscribed Feeds</h2>
                  <p className="panel-subtitle">
                    Conditional HTTP polling with ETag, status codes, and retry diagnostics.
                  </p>
                </div>
                <span className="result-meta">{feeds.length} total</span>
              </div>
              <div className="table-wrap">
                {loadingCore && feeds.length === 0 ? (
                  <div className="panel-body">Loading feeds…</div>
                ) : feeds.length === 0 ? (
                  <div className="panel-body">
                    <p className="panel-subtitle">No feeds subscribed yet.</p>
                  </div>
                ) : (
                  <table className="data-table">
                    <thead>
                      <tr>
                        <th>Feed</th>
                        <th>Category</th>
                        <th>HTTP / Diagnostics</th>
                        <th>Schedule</th>
                        <th>Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {feeds.map((feed) => {
                        const source = sourceMaps.byId.get(feed.source_id);
                        const isPolling = Boolean(pollingIds[feed.id]);
                        const lastPoll = pollResults[feed.id];
                        const statusCode = lastPoll?.http_status ?? feed.last_http_status;
                        const statusTone = formatHTTPStatusTone(statusCode);
                        const isConfirmingDelete = confirmDeleteFeedId === feed.id;

                        return (
                          <tr key={feed.id} className={feed.enabled ? '' : 'row-disabled'}>
                            <td>
                              <div className="cell-primary">{feed.name}</div>
                              <div className="cell-sub mono">
                                <span className="truncate" title={feed.url}>
                                  {feed.url}
                                </span>
                              </div>
                              <div className="cell-sub">
                                {source ? source.display_name : feed.source_id} · {feed.feed_type}
                              </div>
                            </td>
                            <td>
                              <span className="chip">{feed.category}</span>
                              {!feed.enabled && (
                                <div className="cell-sub">Paused</div>
                              )}
                            </td>
                            <td>
                              <div className="btn-group">
                                {statusCode ? (
                                  <span className={`chip mono ${statusTone}`}>
                                    HTTP {statusCode}
                                  </span>
                                ) : (
                                  <span className="chip">Never polled</span>
                                )}
                                {feed.consecutive_failures > 0 && (
                                  <span className="chip err">
                                    {feed.consecutive_failures} fail
                                    {feed.consecutive_failures === 1 ? '' : 's'}
                                  </span>
                                )}
                              </div>
                              {feed.etag && (
                                <div className="cell-sub mono" title={feed.etag}>
                                  ETag: <span className="truncate">{feed.etag}</span>
                                </div>
                              )}
                              {lastPoll && !lastPoll.error && (
                                <div className="cell-poll-msg">
                                  {lastPoll.not_modified
                                    ? 'Not modified (cache hit)'
                                    : `${lastPoll.items_seen} seen · ${lastPoll.items_inserted} inserted`}
                                </div>
                              )}
                              {(lastPoll?.error || feed.last_error) && (
                                <div className="cell-error">
                                  {lastPoll?.error || feed.last_error}
                                </div>
                              )}
                            </td>
                            <td>
                              <div>Every {formatInterval(feed.poll_interval_seconds)}</div>
                              <div
                                className="cell-sub"
                                title={formatExactTime(feed.last_checked_at)}
                              >
                                Checked: {formatRelativeTime(feed.last_checked_at)}
                              </div>
                              <div
                                className="cell-sub"
                                title={formatExactTime(feed.next_poll_at)}
                              >
                                Next: {formatRelativeTime(feed.next_poll_at)}
                              </div>
                            </td>
                            <td>
                              <div className="btn-group">
                                <button
                                  type="button"
                                  className="btn btn-primary btn-sm"
                                  disabled={isPolling}
                                  onClick={() => void handlePollNow(feed)}
                                >
                                  {isPolling ? 'Polling…' : 'Poll Now'}
                                </button>
                                <button
                                  type="button"
                                  className="btn btn-sm"
                                  onClick={() => void handleToggleFeed(feed)}
                                >
                                  {feed.enabled ? 'Disable' : 'Enable'}
                                </button>
                                {isConfirmingDelete ? (
                                  <>
                                    <button
                                      type="button"
                                      className="btn btn-danger btn-sm"
                                      onClick={() => void handleDeleteFeed(feed)}
                                    >
                                      Confirm
                                    </button>
                                    <button
                                      type="button"
                                      className="btn btn-ghost btn-sm"
                                      onClick={() => setConfirmDeleteFeedId(null)}
                                    >
                                      Cancel
                                    </button>
                                  </>
                                ) : (
                                  <button
                                    type="button"
                                    className="btn btn-ghost btn-sm"
                                    onClick={() => setConfirmDeleteFeedId(feed.id)}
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

            <section className="panel">
              <div className="panel-header">
                <div>
                  <h2 className="panel-title">Resolved Sources</h2>
                  <p className="panel-subtitle">
                    Field precedence: user override &gt; rating packs (priority DESC) &gt; adapter defaults.
                  </p>
                </div>
                <span className="result-meta">{sources.length} sources</span>
              </div>
              <div className="table-wrap">
                {sources.length === 0 ? (
                  <div className="panel-body">
                    <p className="panel-subtitle">No sources loaded yet.</p>
                  </div>
                ) : (
                  <table className="data-table">
                    <thead>
                      <tr>
                        <th>Outlet</th>
                        <th>Lean</th>
                        <th>Factuality</th>
                        <th>Ownership &amp; Funding</th>
                        <th>Resolution</th>
                        <th>Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {sources.map((source) => {
                        const lean = normalizeLean(source.lean);
                        const factualityLabel = formatFactuality(source.factuality);
                        const overridden = hasUserOverride(source.field_sources);
                        const isEditing = editingSourceId === source.id;
                        const homepage = safeExternalURL(source.homepage_url);

                        return (
                          <SourceRowGroup
                            key={source.id}
                            source={source}
                            lean={lean}
                            factualityLabel={factualityLabel}
                            overridden={overridden}
                            isEditing={isEditing}
                            homepage={homepage}
                            draft={overrideDraft}
                            saving={savingOverride}
                            onDraftChange={setOverrideDraft}
                            onToggleEdit={() => openOverrideEditor(source)}
                            onSave={() => void handleSaveOverride(source)}
                            onClear={() => void handleClearOverride(source)}
                          />
                        );
                      })}
                    </tbody>
                  </table>
                )}
              </div>
            </section>
          </>
        )}

        {activeTab === 'adapters' && (
          <>
            <section className="panel">
              <div className="panel-header">
                <div>
                  <h2 className="panel-title">Loaded YAML Adapters</h2>
                  <p className="panel-subtitle">
                    Built-in and custom publisher manifests governing extraction, rate limits, and auth mode.
                  </p>
                </div>
                <span className="result-meta">{adapters.length} adapters</span>
              </div>
              <div className="table-wrap">
                {adapters.length === 0 ? (
                  <div className="panel-body">
                    <p className="panel-subtitle">No adapters loaded.</p>
                  </div>
                ) : (
                  <table className="data-table">
                    <thead>
                      <tr>
                        <th>Adapter</th>
                        <th>Auth Mode</th>
                        <th>Wire</th>
                        <th>Feeds</th>
                        <th>Domains</th>
                      </tr>
                    </thead>
                    <tbody>
                      {adapters.map((adapter) => {
                        const adapterFeeds = asArray(adapter.feeds);
                        const domains = asArray(adapter.domains);
                        const expanded = Boolean(expandedAdapterIds[adapter.id]);
                        const homepage = safeExternalURL(adapter.homepage);

                        return (
                          <tr key={adapter.id}>
                            <td>
                              <div className="cell-primary">
                                {homepage ? (
                                  <a
                                    href={homepage}
                                    target="_blank"
                                    rel="noopener noreferrer"
                                  >
                                    {adapter.name}
                                  </a>
                                ) : (
                                  adapter.name
                                )}
                              </div>
                              <div className="cell-sub mono">
                                {adapter.id} · lang: {adapter.language || 'en'}
                              </div>
                            </td>
                            <td>
                              <span
                                className={`chip mono${
                                  adapter.auth?.mode === 'none' ? '' : ' paywall'
                                }`}
                              >
                                {adapter.auth?.mode || 'none'}
                              </span>
                            </td>
                            <td>
                              {adapter.is_wire_service ? (
                                <span className="chip wire">Wire</span>
                              ) : (
                                <span className="cell-sub">Standard</span>
                              )}
                            </td>
                            <td>
                              <button
                                type="button"
                                className="btn btn-ghost btn-sm"
                                onClick={() =>
                                  setExpandedAdapterIds((prev) => ({
                                    ...prev,
                                    [adapter.id]: !prev[adapter.id],
                                  }))
                                }
                              >
                                {adapterFeeds.length} feed
                                {adapterFeeds.length === 1 ? '' : 's'}{' '}
                                {expanded ? '▴' : '▾'}
                              </button>
                              {expanded && adapterFeeds.length > 0 && (
                                <ul className="adapter-feeds-list">
                                  {adapterFeeds.map((af) => (
                                    <li key={af.id}>
                                      <strong>{af.name}</strong> ({af.category},{' '}
                                      {formatInterval(af.poll_interval)})
                                      <div className="mono cell-sub">{af.url}</div>
                                    </li>
                                  ))}
                                </ul>
                              )}
                            </td>
                            <td>
                              <div className="domain-list">
                                {domains.map((domain) => (
                                  <span key={domain} className="chip mono">
                                    {domain}
                                  </span>
                                ))}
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

            <section className="panel">
              <div className="panel-header">
                <div>
                  <h2 className="panel-title">Rating Packs</h2>
                  <p className="panel-subtitle">
                    Higher priority wins when two enabled packs define the same outlet field.
                  </p>
                </div>
                <span className="result-meta">{ratingPacks.length} packs</span>
              </div>
              <div className="table-wrap">
                {ratingPacks.length === 0 ? (
                  <div className="panel-body">
                    <p className="panel-subtitle">No rating packs loaded.</p>
                  </div>
                ) : (
                  <table className="data-table">
                    <thead>
                      <tr>
                        <th>Pack</th>
                        <th>Metadata</th>
                        <th>Entries</th>
                        <th>Priority</th>
                        <th>Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {ratingPacks.map((pack) => {
                        const busy = Boolean(savingPackIds[pack.id]);
                        const isConfirmingDelete = confirmDeletePackId === pack.id;

                        return (
                          <tr key={pack.id} className={pack.enabled ? '' : 'row-disabled'}>
                            <td>
                              <div className="cell-primary">{pack.name}</div>
                              <div className="cell-sub mono">
                                {pack.id} · v{pack.version}
                              </div>
                            </td>
                            <td>
                              <div>{pack.license || 'Unspecified license'}</div>
                              <div className="cell-sub">
                                {pack.maintainer ? `By ${pack.maintainer}` : '—'}
                                {pack.source_file ? ` · ${pack.source_file}` : ''}
                              </div>
                            </td>
                            <td>
                              <span className="chip mono">{pack.entry_count}</span>
                            </td>
                            <td>
                              <div className="btn-group">
                                <input
                                  type="number"
                                  className="inline-input"
                                  aria-label={`Priority for ${pack.name}`}
                                  value={priorityDrafts[pack.id] ?? String(pack.priority)}
                                  onChange={(evt) =>
                                    setPriorityDrafts((prev) => ({
                                      ...prev,
                                      [pack.id]: evt.target.value,
                                    }))
                                  }
                                />
                                <button
                                  type="button"
                                  className="btn btn-sm"
                                  disabled={busy}
                                  onClick={() => void handleSavePackPriority(pack)}
                                >
                                  Save
                                </button>
                              </div>
                            </td>
                            <td>
                              <div className="btn-group">
                                <button
                                  type="button"
                                  className="btn btn-sm"
                                  disabled={busy}
                                  onClick={() => void handleTogglePack(pack)}
                                >
                                  {pack.enabled ? 'Disable' : 'Enable'}
                                </button>
                                {isConfirmingDelete ? (
                                  <>
                                    <button
                                      type="button"
                                      className="btn btn-danger btn-sm"
                                      disabled={busy}
                                      onClick={() => void handleDeletePack(pack)}
                                    >
                                      Confirm
                                    </button>
                                    <button
                                      type="button"
                                      className="btn btn-ghost btn-sm"
                                      onClick={() => setConfirmDeletePackId(null)}
                                    >
                                      Cancel
                                    </button>
                                  </>
                                ) : (
                                  <button
                                    type="button"
                                    className="btn btn-ghost btn-sm"
                                    disabled={busy}
                                    onClick={() => setConfirmDeletePackId(pack.id)}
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
          </>
        )}
        {activeTab === 'alerts' && (
          <AlertsPanel
            settings={settings}
            deliveriesRefreshKey={alertsRefreshKey}
            onSettingsChange={(next) => setSettings(next)}
            onDeliveriesCountChange={setAlertDeliveriesCount}
            onUnauthorized={handleUnauthorized}
          />
        )}

        {activeTab === 'archives' && (
          <ArchivesPanel
            archives={archives}
            loading={loadingArchives}
            onRefresh={() => void fetchArchives()}
            onDeleted={handleArchiveDeleted}
          />
        )}

        {activeTab === 'security' && (
          <VaultSecurityPanel
            authStatus={authStatus}
            onAuthStatusChange={(next) => setAuthStatus(next)}
            onSessionLoggedOut={handleSessionLoggedOut}
            health={health}
            settings={settings}
            onSettingsUpdated={(next) => setSettings(next)}
            onAuthChanged={() => void refreshAuthStatusSilently()}
          />
        )}
      </main>

      <ReaderModal
        target={readerTarget}
        onClose={() => setReaderTarget(null)}
        onStateChange={applyArticleState}
        onArchiveCreated={handleArchiveCreated}
      />

      <SettingsDrawer
        open={settingsOpen}
        settings={settings}
        saving={savingSettings}
        error={settingsError}
        onClose={() => setSettingsOpen(false)}
        onSave={handleSaveSettings}
      />
    </div>
  );
}

interface SourceRowGroupProps {
  source: SourceRecord;
  lean: LeanBucket;
  factualityLabel: string | null;
  overridden: boolean;
  isEditing: boolean;
  homepage: string | null;
  draft: OverrideDraft;
  saving: boolean;
  onDraftChange: (next: OverrideDraft) => void;
  onToggleEdit: () => void;
  onSave: () => void;
  onClear: () => void;
}

function SourceRowGroup({
  source,
  lean,
  factualityLabel,
  overridden,
  isEditing,
  homepage,
  draft,
  saving,
  onDraftChange,
  onToggleEdit,
  onSave,
  onClear,
}: SourceRowGroupProps) {
  const fieldSummary = Object.entries(source.field_sources ?? {})
    .map(([field, origin]) => `${field}: ${origin}`)
    .join(' · ');

  return (
    <>
      <tr>
        <td>
          <div className="cell-primary">
            {homepage ? (
              <a href={homepage} target="_blank" rel="noopener noreferrer">
                {source.display_name}
              </a>
            ) : (
              source.display_name
            )}
          </div>
          <div className="cell-sub mono">
            {normalizeDomain(source.domain)}
            {source.is_wire_service ? ' · wire' : ''}
          </div>
        </td>
        <td>
          <span className={`spectrum-badge ${lean}`}>{LEAN_LABELS[lean]}</span>
        </td>
        <td>{factualityLabel ?? '—'}</td>
        <td>
          <div>{source.ownership || '—'}</div>
          {source.funding_type && (
            <div className="cell-sub">{source.funding_type}</div>
          )}
        </td>
        <td>
          <div className="btn-group">
            {overridden ? (
              <span className="chip override">User Override</span>
            ) : (
              <span className="chip">Auto-resolved</span>
            )}
            {source.is_wire_service && <span className="chip wire">Wire</span>}
          </div>
          {fieldSummary && (
            <div className="cell-sub truncate" title={fieldSummary}>
              {fieldSummary}
            </div>
          )}
        </td>
        <td>
          <div className="btn-group">
            <button type="button" className="btn btn-sm" onClick={onToggleEdit}>
              {isEditing ? 'Close' : 'Override'}
            </button>
            {overridden && !isEditing && (
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                disabled={saving}
                onClick={onClear}
              >
                Clear
              </button>
            )}
          </div>
        </td>
      </tr>

      {isEditing && (
        <tr>
          <td colSpan={6} className="override-panel">
            <div className="form-grid">
              <div className="field">
                <label htmlFor={`ovr-lean-${source.id}`}>Lean</label>
                <select
                  id={`ovr-lean-${source.id}`}
                  value={draft.lean}
                  onChange={(evt) => onDraftChange({ ...draft, lean: evt.target.value })}
                >
                  {LEAN_OPTIONS.map((opt) => (
                    <option key={opt} value={opt}>
                      {LEAN_LABELS[opt]}
                    </option>
                  ))}
                </select>
              </div>
              <div className="field">
                <label htmlFor={`ovr-fact-${source.id}`}>Factuality (0–1)</label>
                <input
                  id={`ovr-fact-${source.id}`}
                  type="number"
                  step="0.01"
                  min="0"
                  max="1"
                  placeholder="0.85"
                  value={draft.factuality}
                  onChange={(evt) =>
                    onDraftChange({ ...draft, factuality: evt.target.value })
                  }
                />
              </div>
              <div className="field">
                <label htmlFor={`ovr-own-${source.id}`}>Ownership</label>
                <input
                  id={`ovr-own-${source.id}`}
                  type="text"
                  value={draft.ownership}
                  onChange={(evt) =>
                    onDraftChange({ ...draft, ownership: evt.target.value })
                  }
                />
              </div>
              <div className="field">
                <label htmlFor={`ovr-fund-${source.id}`}>Funding Type</label>
                <input
                  id={`ovr-fund-${source.id}`}
                  type="text"
                  placeholder="nonprofit"
                  value={draft.funding_type}
                  onChange={(evt) =>
                    onDraftChange({ ...draft, funding_type: evt.target.value })
                  }
                />
              </div>
              <div className="field">
                <label htmlFor={`ovr-notes-${source.id}`}>Notes</label>
                <input
                  id={`ovr-notes-${source.id}`}
                  type="text"
                  placeholder="Optional reason"
                  value={draft.notes}
                  onChange={(evt) =>
                    onDraftChange({ ...draft, notes: evt.target.value })
                  }
                />
              </div>
              <div className="btn-group">
                <label className="field-check">
                  <input
                    type="checkbox"
                    checked={draft.is_wire_service}
                    onChange={(evt) =>
                      onDraftChange({
                        ...draft,
                        is_wire_service: evt.target.checked,
                      })
                    }
                  />
                  Wire service
                </label>
              </div>
              <div className="btn-group">
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  disabled={saving}
                  onClick={onSave}
                >
                  {saving ? 'Saving…' : 'Save Override'}
                </button>
                {overridden && (
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    disabled={saving}
                    onClick={onClear}
                  >
                    Reset Override
                  </button>
                )}
              </div>
            </div>
          </td>
        </tr>
      )}
    </>
  );
}
