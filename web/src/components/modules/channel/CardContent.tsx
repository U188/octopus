import { useState } from 'react';
import {
	Trash2,
	CheckCircle2,
	XCircle,
	FileText,
	DollarSign,
	Clock,
	Activity,
	TrendingUp,
	Globe,
	Key,
	Wrench,
	Database,
	Gauge,
	ShieldOff,
	ShieldCheck,
	type LucideIcon,
} from 'lucide-react';
import { useUpdateChannel, useDeleteChannel, useEnableChannel, useClearChannelResponsesToolAutoDenylist, type Channel, type UpdateChannelRequest } from '@/api/endpoints/channel';
import { ProxySelector } from '@/components/modules/proxy-pool/ProxySelector';
import {
    MorphingDialogTitle,
    MorphingDialogDescription,
    MorphingDialogClose,
    useMorphingDialog,
} from '@/components/ui/morphing-dialog';
import { Tabs, TabsContents, TabsContent } from '@/components/animate-ui/primitives/animate/tabs';
import { type StatsMetricsFormatted, useStatsChannel24h } from '@/api/endpoints/stats';
import { useTranslations } from 'next-intl';
import { toast } from '@/components/common/Toast';
import { Button } from '@/components/ui/button';
import { ChannelForm, type ChannelFormData } from './Form';
import { formatCount, formatMoney, formatTime } from '@/lib/utils';
import { Badge } from '@/components/ui/badge';
import { cn } from '@/lib/utils';
import { useJumpStore } from '@/stores/jump';
import { ChannelTestConversationPanel } from './TestConversationPanel';

export function CardContent({ channel, stats }: { channel: Channel; stats: StatsMetricsFormatted }) {
    const { setIsOpen } = useMorphingDialog();
	const updateChannel = useUpdateChannel();
	const enableChannel = useEnableChannel();
	const deleteChannel = useDeleteChannel();
	const clearResponsesToolAutoDenylist = useClearChannelResponsesToolAutoDenylist();
	const requestJump = useJumpStore((state) => state.requestJump);
    const [isEditing, setIsEditing] = useState(false);
    const [isConfirmingDelete, setIsConfirmingDelete] = useState(false);
    const [formData, setFormData] = useState<ChannelFormData>({
        name: channel.name,
        type: channel.type,
        no_auth: channel.no_auth,
        enabled: channel.enabled,
        base_urls: channel.base_urls?.length ? channel.base_urls : [{ url: '', delay: 0 }],
        custom_header: channel.custom_header ?? [],
        ws_mode: channel.ws_mode ?? 'inherit',
        proxy_mode: channel.proxy_mode ?? 'direct',
        proxy_config_id: channel.proxy_config_id ?? null,
        param_override: channel.param_override ?? '',
        responses_tool_denylist: (channel.responses_tool_denylist ?? []).join('\n'),
        keys: channel.keys.length > 0
            ? channel.keys.map((k) => ({
                id: k.id,
                enabled: k.enabled,
                channel_key: k.channel_key,
                status_code: k.status_code,
                last_use_time_stamp: k.last_use_time_stamp,
                total_cost: k.total_cost,
                remark: k.remark,
            }))
            : [{ enabled: true, channel_key: '', remark: '' }],
        model: channel.model,
        custom_model: channel.custom_model,
        auto_sync: channel.auto_sync,
        auto_group: channel.auto_group,
        match_regex: channel.match_regex ?? '',
    });
    const t = useTranslations('channel.detail');
    const tProxy = useTranslations('proxyPool');

    const currentView = isEditing ? 'editing' : 'viewing';
    const manualResponsesToolDenylist = channel.responses_tool_denylist ?? [];
    const activeResponsesToolAutoDenylist = channel.responses_tool_auto_denylist ?? [];

    const baseUrlsEqual = (a: Channel['base_urls'] | undefined, b: Channel['base_urls'] | undefined) =>
        JSON.stringify(a ?? []) === JSON.stringify(b ?? []);
    const headersEqual = (a: Channel['custom_header'] | undefined, b: Channel['custom_header'] | undefined) =>
        JSON.stringify(a ?? []) === JSON.stringify(b ?? []);

    const handleUpdate = (event: React.FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        const req: UpdateChannelRequest = { id: channel.id };

        // only send changed fields to avoid accidental clears
        if (formData.name !== channel.name) req.name = formData.name;
        if (formData.type !== channel.type) req.type = formData.type;
        if (formData.enabled !== channel.enabled) req.enabled = formData.enabled;
        if (formData.no_auth !== channel.no_auth) req.no_auth = formData.no_auth;
        if (!baseUrlsEqual(formData.base_urls, channel.base_urls)) {
            req.base_urls = (formData.base_urls ?? []).filter((u) => u.url.trim()).map((u) => ({
                url: u.url.trim(),
                delay: Number(u.delay || 0),
            }));
        }
        if (formData.model !== channel.model) req.model = formData.model;
        if (formData.custom_model !== channel.custom_model) req.custom_model = formData.custom_model;
        if (formData.proxy_mode === 'pool' && !formData.proxy_config_id) {
            toast.error(tProxy('selectRequired'));
            return;
        }
        if (formData.proxy_mode !== channel.proxy_mode) req.proxy_mode = formData.proxy_mode;
        if ((formData.proxy_config_id ?? null) !== (channel.proxy_config_id ?? null) || formData.proxy_mode !== channel.proxy_mode) {
            req.proxy_config_id = formData.proxy_mode === 'pool' ? formData.proxy_config_id : null;
        }
        if (formData.auto_sync !== channel.auto_sync) req.auto_sync = formData.auto_sync;
        if (formData.auto_group !== channel.auto_group) req.auto_group = formData.auto_group;
        if ((formData.ws_mode ?? 'inherit') !== (channel.ws_mode ?? 'inherit')) req.ws_mode = formData.ws_mode;

        if (!headersEqual(formData.custom_header, channel.custom_header)) {
            req.custom_header = (formData.custom_header ?? [])
                .map((h) => ({ header_key: h.header_key.trim(), header_value: h.header_value }))
                .filter((h) => h.header_key && h.header_value !== '');
        }


        const nextParamOverride = formData.param_override.trim();
        const curParamOverride = channel.param_override ?? '';
        if (nextParamOverride !== curParamOverride) {
            // Empty string means "clear" for patch semantics; backend maps it to NULL.
            req.param_override = nextParamOverride;
        }

        const nextResponsesToolDenylist = parseToolDenylist(formData.responses_tool_denylist);
        const curResponsesToolDenylist = parseToolDenylist((channel.responses_tool_denylist ?? []).join('\n'));
        if (JSON.stringify(nextResponsesToolDenylist) !== JSON.stringify(curResponsesToolDenylist)) {
            req.responses_tool_denylist = nextResponsesToolDenylist;
        }

        const nextMatchRegex = formData.match_regex.trim();
        const curMatchRegex = channel.match_regex ?? '';
        if (nextMatchRegex !== curMatchRegex) {
            // Empty string means "clear" for patch semantics; backend maps it to NULL.
            req.match_regex = nextMatchRegex;
        }

        const originalKeys = channel.keys;
        const originalByID = new Map(originalKeys.map((k) => [k.id, k]));
        const nextKeys = formData.keys ?? [];

        const nextIDs = new Set(nextKeys.filter((k) => typeof k.id === 'number').map((k) => k.id as number));
        const keys_to_delete = originalKeys.filter((k) => !nextIDs.has(k.id)).map((k) => k.id);

        const keys_to_add = nextKeys
            .filter((k) => !k.id && k.channel_key.trim())
            .map((k) => ({ enabled: k.enabled, channel_key: k.channel_key, remark: k.remark ?? '' }));

        const keys_to_update = nextKeys
            .filter((k) => typeof k.id === 'number' && originalByID.has(k.id as number))
            .map((k) => {
                const orig = originalByID.get(k.id as number)!;
                const u: { id: number; enabled?: boolean; channel_key?: string; remark?: string } = { id: k.id as number };
                if (k.enabled !== orig.enabled) u.enabled = k.enabled;
                if (k.channel_key !== orig.channel_key) u.channel_key = k.channel_key;
                if ((k.remark ?? '') !== orig.remark) u.remark = k.remark ?? '';
                return Object.keys(u).length > 1 ? u : null;
            })
            .filter((u) => u !== null) as Array<{ id: number; enabled?: boolean; channel_key?: string; remark?: string }>;

        if (keys_to_add.length > 0) req.keys_to_add = keys_to_add;
        if (keys_to_update.length > 0) req.keys_to_update = keys_to_update;
        if (keys_to_delete.length > 0) req.keys_to_delete = keys_to_delete;

        updateChannel.mutate(req, {
            onSuccess: () => {
                setIsEditing(false);
                setIsOpen(false);
            }
        });
    };

    const handleDeleteClick = () => {
        if (!isConfirmingDelete) {
            setIsConfirmingDelete(true);
            return;
        }

        setIsOpen(false);
        setTimeout(() => {
            deleteChannel.mutate(channel.id);
        }, 300);
    };

    const handleClearResponsesToolAutoDenylist = () => {
        clearResponsesToolAutoDenylist.mutate(
            { id: channel.id },
            {
                onSuccess: () => {
                    toast.success(t('responsesToolAutoDenylistCleared'));
                },
                onError: (error) => {
                    const errorMessage = error instanceof Error ? error.message : String(error);
                    toast.error(t('responsesToolAutoDenylistClearFailed'), { description: errorMessage });
                },
            },
        );
    };

    const handleManagedSourceJump = (target: 'site' | 'site-channel') => {
        if (!channel.managed_source) return;
        setIsOpen(false);
        requestJump(
            target === 'site'
                ? {
                    kind: 'site-account',
                    siteId: channel.managed_source.site_id,
                    accountId: channel.managed_source.site_account_id,
                }
                : {
                    kind: 'site-channel-account',
                    siteId: channel.managed_source.site_id,
                    accountId: channel.managed_source.site_account_id,
                },
        );
    };

    const handleEnableChange = (enabled: boolean) => {
        enableChannel.mutate({ id: channel.id, enabled }, {
            onSuccess: () => toast.success(t(enabled ? 'actions.enabled' : 'actions.blocked')),
            onError: (error) => toast.error(error.message),
        });
    };

    return (
        <>
            <MorphingDialogTitle>
                <header className="mb-6 flex items-center justify-between">
                    <h2 className="min-w-0 flex-1 truncate text-2xl font-bold text-card-foreground">
                        {isEditing ? t('title.edit') : t('title.view')}
                    </h2>
                    {channel.managed ? (
                        <Badge variant="outline" className="ml-3 border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300">
                            站点投影
                        </Badge>
                    ) : null}
                    {!channel.managed ? <ChannelTestConversationPanel channel={channel} /> : null}
                    <MorphingDialogClose
                        className="relative top-0 right-0"
                        variants={{
                            initial: { opacity: 0, scale: 0.8 },
                            animate: { opacity: 1, scale: 1 },
                            exit: { opacity: 0, scale: 0.8 }
                        }}
                    />
                </header>
            </MorphingDialogTitle>

            <MorphingDialogDescription>
                <Tabs value={currentView}>
                    <TabsContents>
                        <TabsContent value="viewing" >
                            <div className="max-h-[60vh] overflow-y-auto space-y-4 sm:space-y-5">
                                {channel.managed ? (
                                    <section className="rounded-2xl border border-amber-500/30 bg-amber-500/10 p-4 text-sm text-amber-800 dark:text-amber-200">
                                        <div>
                                            这是站点账号自动投影生成的托管 channel。请到站点管理中修改账号、分组、模型、代理或启停状态；该页面不再允许直接编辑、删除或启停，避免被后续投影覆盖。
                                        </div>
                                        {channel.managed_source ? (
                                            <div className="mt-3 flex flex-wrap gap-2">
                                                <Button
                                                    type="button"
                                                    variant="outline"
                                                    size="sm"
                                                    className="rounded-xl border-amber-500/30 bg-white/70 text-amber-900 hover:bg-white dark:bg-background/40 dark:text-amber-100"
                                                    onClick={() => handleManagedSourceJump('site')}
                                                >
                                                    查看来源站点
                                                </Button>
                                                <Button
                                                    type="button"
                                                    variant="outline"
                                                    size="sm"
                                                    className="rounded-xl border-amber-500/30 bg-white/70 text-amber-900 hover:bg-white dark:bg-background/40 dark:text-amber-100"
                                                    onClick={() => handleManagedSourceJump('site-channel')}
                                                >
                                                    查看站点渠道
                                                </Button>
                                            </div>
                                        ) : null}
                                    </section>
                                ) : null}
                                {!channel.managed ? (
                                    <section className="rounded-2xl border border-border/70 bg-background/70 p-4">
                                        <div className="flex flex-wrap items-center justify-between gap-3">
                                            <div className="min-w-0">
                                                <h3 className="text-sm font-semibold text-card-foreground">{t('proxySettings')}</h3>
                                                <p className="mt-1 text-xs text-muted-foreground">
                                                    {tProxy(`mode.${channel.proxy_mode}`)}
                                                    {channel.proxy_mode === 'pool' && channel.proxy_config_id ? ` · #${channel.proxy_config_id}` : ''}
                                                </p>
                                            </div>
                                            <Button type="button" variant="outline" size="sm" className="rounded-xl" onClick={() => setIsEditing(true)}>
                                                <Globe className="size-4" />
                                                {t('actions.configureProxy')}
                                            </Button>
                                        </div>
                                    </section>
                                ) : null}
                                <section className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-border/70 bg-background/70 p-4">
                                    <div className="flex items-center gap-3">
                                        {channel.enabled ? <ShieldCheck className="size-5 text-emerald-500" /> : <ShieldOff className="size-5 text-destructive" />}
                                        <div>
                                            <p className="text-sm font-semibold text-card-foreground">{channel.enabled ? t('actions.enabled') : t('actions.blocked')}</p>
                                            <p className="text-xs text-muted-foreground">{t('channelAvailabilityHint')}</p>
                                        </div>
                                    </div>
                                    {!channel.managed ? (
                                        <Button type="button" variant={channel.enabled ? 'outline' : 'default'} size="sm" className="rounded-xl" disabled={enableChannel.isPending} onClick={() => handleEnableChange(!channel.enabled)}>
                                            {channel.enabled ? t('actions.block') : t('actions.enable')}
                                        </Button>
                                    ) : null}
                                </section>
                                <Channel24hMetrics channelID={channel.id} enabled={!isEditing} />
                                <dl className="grid gap-3 grid-cols-1 sm:grid-cols-3">
                                    <div className="rounded-2xl border bg-linear-to-br from-chart-1/10 to-chart-1/5 p-3 sm:p-4">
                                        <dt className="flex items-center gap-2 mb-2 text-xs font-medium text-muted-foreground">
                                            <Activity className="size-4 text-chart-1" />
                                            {t('metrics.totalRequests')}
                                        </dt>
                                        <dd className="text-xl sm:text-2xl font-bold text-chart-1">
                                            {stats.request_count.formatted.value}
                                            <span className="text-xs font-normal ml-1 text-muted-foreground">{stats.request_count.formatted.unit}</span>
                                        </dd>
                                    </div>

                                    <div className="rounded-2xl border bg-linear-to-br from-chart-3/10 to-chart-3/5 p-3 sm:p-4">
                                        <dt className="flex items-center gap-2 mb-2 text-xs font-medium text-muted-foreground">
                                            <FileText className="size-4 text-chart-3" />
                                            {t('metrics.totalToken')}
                                        </dt>
                                        <dd className="text-xl sm:text-2xl font-bold text-chart-3">
                                            {stats.total_token.formatted.value}
                                            <span className="text-xs font-normal ml-1 text-muted-foreground">{stats.total_token.formatted.unit}</span>
                                        </dd>
                                    </div>

                                    <div className="rounded-2xl border bg-linear-to-br from-chart-5/10 to-chart-5/5 p-3 sm:p-4">
                                        <dt className="flex items-center gap-2 mb-2 text-xs font-medium text-muted-foreground">
                                            <DollarSign className="size-4 text-chart-5" />
                                            {t('metrics.totalCost')}
                                        </dt>
                                        <dd className="text-xl sm:text-2xl font-bold text-chart-5">
                                            {stats.total_cost.formatted.value}
                                            <span className="text-xs font-normal ml-1 text-muted-foreground">{stats.total_cost.formatted.unit}</span>
                                        </dd>
                                    </div>
                                </dl>

                                {/* 请求详情 */}
                                <section className="space-y-3">
                                    <h4 className="flex items-center gap-2 text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                                        <TrendingUp className="size-3.5" />
                                        {t('sections.requests')}
                                    </h4>
                                    <dl className="grid gap-3 grid-cols-1 sm:grid-cols-2">
                                        <div className="rounded-2xl border bg-card p-3 sm:p-4 transition-colors hover:bg-accent/5">
                                            <dt className="flex items-center gap-2 mb-2 text-xs text-muted-foreground">
                                                <CheckCircle2 className="size-4 text-accent" />
                                                {t('metrics.successRequests')}
                                            </dt>
                                            <dd className="text-2xl font-bold text-accent">
                                                {stats.request_success.formatted.value}
                                                <span className="text-sm font-normal ml-1 text-muted-foreground">{stats.request_success.formatted.unit}</span>
                                            </dd>
                                        </div>

                                        <div className="rounded-2xl border bg-card p-3 sm:p-4 transition-colors hover:bg-accent/5">
                                            <dt className="flex items-center gap-2 mb-2 text-xs text-muted-foreground">
                                                <XCircle className="size-4 text-destructive" />
                                                {t('metrics.failedRequests')}
                                            </dt>
                                            <dd className="text-2xl font-bold text-destructive">
                                                {stats.request_failed.formatted.value}
                                                <span className="text-sm font-normal ml-1 text-muted-foreground">{stats.request_failed.formatted.unit}</span>
                                            </dd>
                                        </div>
                                    </dl>
                                </section>

                                {/* Token 使用 */}
                                <section className="space-y-3">
                                    <h4 className="flex items-center gap-2 text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                                        <FileText className="size-3.5" />
                                        {t('sections.tokens')}
                                    </h4>
                                    <dl className="grid gap-3 grid-cols-1 sm:grid-cols-2">
                                        <div className="rounded-2xl border bg-card p-3 sm:p-4 transition-colors hover:bg-accent/5">
                                            <dt className="flex items-center gap-2 mb-2 text-xs text-muted-foreground">
                                                <div className="size-2 rounded-full bg-chart-1" />
                                                {t('metrics.inputToken')}
                                            </dt>
                                            <dd className="text-2xl font-bold text-card-foreground">
                                                {stats.input_token.formatted.value}
                                                <span className="text-sm font-normal ml-1 text-muted-foreground">{stats.input_token.formatted.unit}</span>
                                            </dd>
                                        </div>

                                        <div className="rounded-2xl border bg-card p-3 sm:p-4 transition-colors hover:bg-accent/5">
                                            <dt className="flex items-center gap-2 mb-2 text-xs text-muted-foreground">
                                                <div className="size-2 rounded-full bg-chart-3" />
                                                {t('metrics.outputToken')}
                                            </dt>
                                            <dd className="text-2xl font-bold text-card-foreground">
                                                {stats.output_token.formatted.value}
                                                <span className="text-sm font-normal ml-1 text-muted-foreground">{stats.output_token.formatted.unit}</span>
                                            </dd>
                                        </div>
                                    </dl>
                                </section>

                                {/* 成本详情 */}
                                <section className="space-y-3">
                                    <h4 className="flex items-center gap-2 text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                                        <DollarSign className="size-3.5" />
                                        {t('sections.costs')}
                                    </h4>
                                    <dl className="grid gap-3 grid-cols-1 sm:grid-cols-2">
                                        <div className="rounded-2xl border bg-card p-3 sm:p-4 transition-colors hover:bg-accent/5">
                                            <dt className="flex items-center gap-2 mb-2 text-xs text-muted-foreground">
                                                <div className="size-2 rounded-full bg-chart-2" />
                                                {t('metrics.inputCost')}
                                            </dt>
                                            <dd className="text-2xl font-bold text-card-foreground">
                                                {stats.input_cost.formatted.value}
                                                <span className="text-sm font-normal ml-1 text-muted-foreground">{stats.input_cost.formatted.unit}</span>
                                            </dd>
                                        </div>

                                        <div className="rounded-2xl border bg-card p-3 sm:p-4 transition-colors hover:bg-accent/5">
                                            <dt className="flex items-center gap-2 mb-2 text-xs text-muted-foreground">
                                                <div className="size-2 rounded-full bg-chart-5" />
                                                {t('metrics.outputCost')}
                                            </dt>
                                            <dd className="text-2xl font-bold text-card-foreground">
                                                {stats.output_cost.formatted.value}
                                                <span className="text-sm font-normal ml-1 text-muted-foreground">{stats.output_cost.formatted.unit}</span>
                                            </dd>
                                        </div>
                                    </dl>
                                </section>

                                {/* Base URLs */}
                                <section className="space-y-3">
                                    <h4 className="flex items-center gap-2 text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                                        <Globe className="size-3.5" />
                                        {t('sections.baseUrls')}
                                    </h4>
                                    <div className="rounded-2xl border bg-card overflow-hidden">
                                        {channel.base_urls?.map((url, i) => (
                                            <div key={i} className="flex items-center justify-between p-3 sm:p-4 border-b last:border-0 hover:bg-accent/5 transition-colors">
                                                <div className="flex flex-col gap-1 min-w-0">
                                                    <span className="font-mono text-sm truncate select-all">{url.url}</span>
                                                </div>
                                                <Badge
                                                    variant="secondary"
                                                    className={cn(
                                                        "h-5 px-1.5 text-xs",
                                                        url.delay < 300
                                                            ? "bg-green-500/15 text-green-700 dark:text-green-400"
                                                            : url.delay < 1000
                                                                ? "bg-orange-500/15 text-orange-700 dark:text-orange-400"
                                                                : "bg-red-500/15 text-red-700 dark:text-red-400"
                                                    )}
                                                >
                                                    {url.delay}ms
                                                </Badge>
                                            </div>
                                        ))}
                                        {(!channel.base_urls || channel.base_urls.length === 0) && (
                                            <div className="p-4 text-sm text-muted-foreground text-center">{t('noBaseUrls')}</div>
                                        )}
                                    </div>
                                </section>

                                {/* Keys */}
                                <section className="space-y-3">
                                    <h4 className="flex items-center gap-2 text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                                        <Key className="size-3.5" />
                                        {t('sections.keys')}
                                    </h4>
                                    <div className="rounded-2xl border bg-card overflow-hidden">
                                        {channel.keys?.map((key) => (
                                            <div key={key.id} className="flex items-center gap-3 p-3 sm:p-4 border-b last:border-0 hover:bg-accent/5 transition-colors">
                                                <div className={cn("size-2 shrink-0 rounded-full", key.enabled ? "bg-emerald-500" : "bg-destructive")} />

                                                <span className="font-mono text-sm truncate min-w-0 flex-1">
                                                    {key.channel_key.length > 10
                                                        ? `${key.channel_key.slice(0, 4)}...${key.channel_key.slice(-4)}`
                                                        : key.channel_key}
                                                </span>

                                                {key.remark && (
                                                    <span className="text-xs text-muted-foreground truncate max-w-24" title={key.remark}>
                                                        {key.remark}
                                                    </span>
                                                )}

                                                <div className="flex items-center gap-2 shrink-0">
                                                    {key.last_use_time_stamp > 0 && (
                                                        <span className="text-xs text-muted-foreground whitespace-nowrap hidden sm:inline-block">
                                                            {new Date(key.last_use_time_stamp * 1000).toLocaleString()}
                                                        </span>
                                                    )}

                                                    {key.status_code !== 0 && (
                                                        <Badge
                                                            variant="secondary"
                                                            className={cn(
                                                                "h-5 px-1.5 text-[10px]",
                                                                key.status_code === 200
                                                                    ? "bg-green-500/15 text-green-700 dark:text-green-400"
                                                                    : key.status_code === 401 ||
                                                                        key.status_code === 403 ||
                                                                        key.status_code === 429 ||
                                                                        key.status_code >= 500
                                                                        ? "bg-red-500/15 text-red-700 dark:text-red-400"
                                                                        : "bg-orange-500/15 text-orange-700 dark:text-orange-400"
                                                            )}
                                                        >
                                                            {key.status_code}
                                                        </Badge>
                                                    )}

                                                    <Badge variant="secondary" className="h-5 px-1.5 text-[10px]">
                                                        {formatMoney(key.total_cost).formatted.value}
                                                        {formatMoney(key.total_cost).formatted.unit}
                                                    </Badge>
                                                </div>
                                            </div>
                                        ))}
                                        {(!channel.keys || channel.keys.length === 0) && (
                                            <div className="p-4 text-sm text-muted-foreground text-center">{t('noKeys')}</div>
                                        )}
                                    </div>
                                </section>

                                <section className="space-y-3">
                                    <h4 className="flex items-center gap-2 text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                                        <Wrench className="size-3.5" />
                                        {t('sections.responsesTools')}
                                    </h4>
                                    <div className="space-y-3 rounded-2xl border bg-card p-3 sm:p-4">
                                        <div>
                                            <div className="mb-2 text-xs font-medium text-muted-foreground">{t('responsesToolDenylist')}</div>
                                            {manualResponsesToolDenylist.length > 0 ? (
                                                <div className="flex flex-wrap gap-2">
                                                    {manualResponsesToolDenylist.map((tool) => (
                                                        <Badge key={tool} variant="secondary" className="rounded-md font-mono">
                                                            {tool}
                                                        </Badge>
                                                    ))}
                                                </div>
                                            ) : (
                                                <div className="text-sm text-muted-foreground">{t('noResponsesToolDenylist')}</div>
                                            )}
                                        </div>
                                        <div>
                                            <div className="mb-2 text-xs font-medium text-muted-foreground">{t('responsesToolAutoDenylist')}</div>
                                            {activeResponsesToolAutoDenylist.length > 0 ? (
                                                <div className="space-y-2">
                                                    {activeResponsesToolAutoDenylist.map((item) => (
                                                        <div key={item.tool} className="rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-muted-foreground">
                                                            <div className="flex flex-wrap items-center gap-2">
                                                                <Badge variant="secondary" className="rounded-md font-mono">{item.tool}</Badge>
                                                                <span>{t('autoRecoverAt', { time: new Date(item.expires_at * 1000).toLocaleString() })}</span>
                                                            </div>
                                                            {item.reason ? <div className="mt-1 break-words">{item.reason}</div> : null}
                                                            {item.last_error ? (
                                                                <div className="mt-2 rounded-md bg-background/70 p-2">
                                                                    <div className="mb-1 font-medium text-muted-foreground">{t('responsesToolLastError')}</div>
                                                                    <div className="max-h-24 overflow-auto whitespace-pre-wrap break-words font-mono text-[11px]">
                                                                        {item.last_error}
                                                                    </div>
                                                                </div>
                                                            ) : null}
                                                        </div>
                                                    ))}
                                                </div>
                                            ) : (
                                                <div className="text-sm text-muted-foreground">{t('noResponsesToolAutoDenylist')}</div>
                                            )}
                                        </div>
                                        {channel.managed ? (
                                            <div className="text-xs text-muted-foreground">{t('managedResponsesToolHint')}</div>
                                        ) : null}
                                    </div>
                                </section>

                                {/* 等待时间 */}
                                <dl className="rounded-2xl border bg-card p-3 sm:p-4 transition-colors hover:bg-accent/5">
                                    <dt className="flex items-center gap-2 mb-2 text-xs text-muted-foreground">
                                        <Clock className="size-4 text-primary" />
                                        {t('metrics.avgWaitTime')}
                                    </dt>
                                    <dd className="text-2xl font-bold text-primary">
                                        {stats.wait_time.formatted.value}
                                        <span className="text-sm font-normal ml-1 text-muted-foreground">{stats.wait_time.formatted.unit}</span>
                                    </dd>
                                </dl>
                            </div>

                            {/* 操作按钮 */}
                            {!channel.managed ? (
                                <div className="grid gap-3 sm:grid-cols-2 pt-2">
                                    <Button
                                        onClick={() => (isConfirmingDelete ? setIsConfirmingDelete(false) : setIsEditing(true))}
                                        variant={isConfirmingDelete ? 'secondary' : 'default'}
                                        className="w-full rounded-2xl h-12"
                                    >
                                        {isConfirmingDelete ? t('actions.cancel') : t('actions.edit')}
                                    </Button>
                                    <Button
                                        onClick={handleDeleteClick}
                                        disabled={deleteChannel.isPending}
                                        variant="destructive"
                                        className="w-full rounded-2xl h-12"
                                    >
                                        <Trash2 className={`size-4 transition-transform ${isConfirmingDelete ? 'scale-110' : ''}`} />
                                        {deleteChannel.isPending
                                            ? t('actions.deleting')
                                            : isConfirmingDelete
                                                ? t('actions.confirmDelete')
                                                : t('actions.delete')}
                                    </Button>
                                </div>
                            ) : null}
                        </TabsContent>

                        <TabsContent value="editing">
                            <ChannelForm
                                formData={formData}
                                onFormDataChange={setFormData}
                                onSubmit={handleUpdate}
                                isPending={updateChannel.isPending}
                                submitText={t('actions.save')}
                                pendingText={t('actions.saving')}
                                onCancel={() => setIsEditing(false)}
                                cancelText={t('actions.cancel')}
                                idPrefix="channel"
                                responsesToolAutoDenylist={channel.responses_tool_auto_denylist}
                                onClearResponsesToolAutoDenylist={handleClearResponsesToolAutoDenylist}
                                isClearingResponsesToolAutoDenylist={clearResponsesToolAutoDenylist.isPending}
                            />
                        </TabsContent>
                    </TabsContents>
                </Tabs>
            </MorphingDialogDescription>
        </>
    );
}

function parseToolDenylist(value: string): string[] {
    return Array.from(new Set(value.split(/[\n,]+/).map((item) => item.trim().toLowerCase()).filter(Boolean)));
}

export function Channel24hMetrics({ channelID, enabled }: { channelID: number; enabled: boolean }) {
    const t = useTranslations('channel.detail');
    const query = useStatsChannel24h(channelID, enabled);

    if (query.isPending) {
        return (
            <section className="space-y-3" aria-busy="true">
                <h4 className="flex items-center gap-2 text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                    <Gauge className="size-3.5" />
                    {t('sections.last24h')}
                </h4>
                <div className="h-28 animate-pulse rounded-2xl border bg-muted/30" />
            </section>
        );
    }

    if (query.isError || !query.data) {
        return (
            <section className="space-y-3">
                <h4 className="flex items-center gap-2 text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                    <Gauge className="size-3.5" />
                    {t('sections.last24h')}
                </h4>
                <div className="rounded-2xl border border-destructive/30 bg-destructive/5 p-4 text-sm text-muted-foreground">
                    {t('metrics.last24hError')}
                </div>
            </section>
        );
    }

    const data = query.data;
    const count = (value: number) => {
        const formatted = formatCount(value).formatted;
        return `${formatted.value}${formatted.unit}`;
    };
    const money = formatMoney(data.total_cost).formatted;
    const latency = formatTime(Math.round(data.average_latency_ms)).formatted;
    const ratio = (value: number | null) => value === null ? '—' : `${(value * 100).toFixed(1)}%`;
    const metrics: Array<{ label: string; value: string; icon: LucideIcon; className: string }> = [
        { label: t('metrics.last24hTotalToken'), value: count(data.input_token + data.output_token), icon: FileText, className: 'text-chart-3' },
        { label: t('metrics.last24hCacheReadRatio'), value: ratio(data.cache_read_ratio), icon: Database, className: 'text-chart-2' },
        { label: t('metrics.last24hRequests'), value: count(data.request_total), icon: Activity, className: 'text-chart-1' },
        { label: t('metrics.last24hSuccessRate'), value: ratio(data.success_rate), icon: CheckCircle2, className: 'text-accent' },
        { label: t('metrics.last24hCost'), value: `${money.value}${money.unit}`, icon: DollarSign, className: 'text-chart-5' },
        { label: t('metrics.last24hLatency'), value: `${latency.value}${latency.unit}`, icon: Clock, className: 'text-primary' },
    ];

    return (
        <section className="space-y-3">
            <h4 className="flex items-center gap-2 text-xs font-semibold text-muted-foreground uppercase tracking-wider">
                <Gauge className="size-3.5" />
                {t('sections.last24h')}
            </h4>
            <dl className="grid gap-3 grid-cols-2 sm:grid-cols-3">
                {metrics.map((metric) => (
                    <div key={metric.label} className="rounded-2xl border bg-card p-3 sm:p-4">
                        <dt className="flex items-center gap-2 text-xs text-muted-foreground">
                            <metric.icon className={cn('size-4', metric.className)} />
                            <span className="truncate">{metric.label}</span>
                        </dt>
                        <dd className={cn('mt-2 text-xl font-bold', metric.className)}>{metric.value}</dd>
                    </div>
                ))}
            </dl>
            <div className="flex flex-wrap gap-x-4 gap-y-1 rounded-2xl border bg-muted/20 p-3 text-xs text-muted-foreground">
                <span>{t('metrics.inputToken')}: {count(data.input_token)}</span>
                <span>{t('metrics.outputToken')}: {count(data.output_token)}</span>
                <span>{t('metrics.cacheReadToken')}: {count(data.cache_read_token)}</span>
                <span>{t('metrics.cacheWriteToken')}: {count(data.cache_write_token)}</span>
                <span>{t('metrics.cacheReadRequestRate')}: {ratio(data.cache_read_request_rate)}</span>
                <span>{t('metrics.usageCoverage')}: {ratio(data.usage_coverage)}</span>
            </div>
            {!data.relay_log_retention_enabled || data.relay_log_dropped_total > 0 ? (
                <div className="rounded-xl border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-200">
                    {t('metrics.last24hIncomplete', { count: data.relay_log_dropped_total })}
                </div>
            ) : null}
        </section>
    );
}
