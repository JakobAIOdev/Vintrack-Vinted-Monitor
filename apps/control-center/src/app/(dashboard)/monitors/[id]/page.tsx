import { db } from "@/lib/db";
import { notFound, redirect } from "next/navigation";
import { auth } from "@/auth";
import { LiveFeed } from "@/components/monitors/live-feed";
import { Button } from "@/components/ui/button";
import { toggleMonitorStatus, deleteMonitor } from "@/actions/monitor";
import {
    ArrowLeft,
    PauseCircle,
    PlayCircle,
    Trash2,
    Tag,
    Globe,
    Zap,
    Pencil,
    Timer,
    Clock3,
} from "lucide-react";
import Link from "next/link";
import { getCategoryLabelsForRegion } from "@/lib/categories.server";
import { getBrandLabels } from "@/lib/brands";
import { getColorLabels } from "@/lib/colors";
import { getSizeLabelsForRegion } from "@/lib/sizes.server";
import {
    getRegionLabel,
    getRegionFlags,
    getRegionCurrencyCode,
    getStatusLocaleForRegionCodes,
} from "@/lib/regions";
import { getStatusLabels } from "@/lib/statuses";
import { getVideoGamePlatformLabels } from "@/lib/video-game-platforms";
import { formatQueryDelay } from "@/lib/monitor-delay";
import { formatQuietHours } from "@/lib/monitor-schedule";
import {
    getMonitorActivationState,
    monitorActivationErrorMessage,
} from "@/lib/monitor-limits";
import {
    MonitorLifecycleStatus,
    ProxyHealthCard,
} from "@/components/monitors/proxy-health";
import { MonitorLiveProvider } from "@/components/monitors/monitor-live-context";
import { MonitorItemCount } from "@/components/monitors/monitor-item-count";
import { MonitorMetricsDialog } from "@/components/monitors/monitor-metrics-dialog";
import { getBannedSellerIds, visibleSellerWhere } from "@/lib/seller-bans";
import { DemoMonitorLease } from "@/components/monitors/demo-monitor-lease";
import { AccountAutomations } from "@/components/monitors/account-automations";
import { getFeatureAccessForUser } from "@/lib/features.server";
import { REGIONS } from "@/lib/regions";
import { inferProxyErrorCode } from "@/lib/proxy-errors";
import {
    loadMonitorRunMetrics,
    monitorRunMetricsWindowStart,
} from "@/lib/monitor-run-metrics";

export default async function MonitorPage({
    params,
}: {
    params: Promise<{ id: string }>;
}) {
    const resolvedParams = await params;
    const session = await auth();
    if (!session?.user?.id) redirect("/login");

    const monitorId = parseInt(resolvedParams.id);

    if (isNaN(monitorId)) return notFound();

    const monitor = await db.monitors.findFirst({
        where: { id: monitorId, userId: session.user.id },
        include: {
            _count: { select: { items: true } },
            proxy_group: { select: { name: true } },
        },
    });

    if (!monitor) return notFound();

    const [
        automations,
        automationAttempts,
        linkedAccount,
        offerAccess,
        messageAccess,
    ] = await Promise.all([
        db.monitor_account_automations.findMany({
            where: { monitor_id: monitor.id },
        }),
        db.account_automation_attempts.findMany({
            where: { monitor_id: monitor.id, user_id: session.user.id },
            orderBy: { created_at: "desc" },
            take: 10,
        }),
        db.vinted_sessions.findUnique({
            where: { userId: session.user.id },
            select: { vinted_user_id: true, domain: true, status: true },
        }),
        getFeatureAccessForUser("auto_offers", session.user.id),
        getFeatureAccessForUser("auto_messages", session.user.id),
    ]);
    const latestUnverifiedAction = linkedAccount
        ? await db.account_automation_attempts.findFirst({
              where: {
                  user_id: session.user.id,
                  account_id: linkedAccount.vinted_user_id,
                  domain: linkedAccount.domain,
                  status: "uncertain",
                  created_at: { gt: new Date(Date.now() - 15 * 60 * 1000) },
              },
              orderBy: { created_at: "desc" },
              select: { created_at: true },
          })
        : null;
    const automationPauseUntil = latestUnverifiedAction
        ? new Date(
              latestUnverifiedAction.created_at.getTime() + 15 * 60 * 1000,
          ).toISOString()
        : undefined;
    const matchingAccount = Boolean(
        linkedAccount?.status === "active" &&
        linkedAccount.vinted_user_id > BigInt(0) &&
        linkedAccount.domain.replace(/^www\./, "") ===
            REGIONS.find((region) => region.code === monitor.region)?.domain,
    );
    const automationSettings = (kind: string) => {
        const config = automations.find((entry) => entry.kind === kind);
        return config
            ? {
                  enabled: config.enabled,
                  discountPercent: config.discount_percent,
                  maxPriceMinor: config.max_price_minor,
                  messageTemplate: config.message_template,
              }
            : undefined;
    };

    const usedBrandIds = (monitor.brand_ids || "")
        .split(",")
        .filter((id) => /^\d+$/.test(id))
        .map((id) => BigInt(id));
    const memberBrands = await db.member_brands.findMany({
        where: {
            userId: session.user.id,
            brand_id: { in: usedBrandIds },
        },
        select: { brand_id: true, label: true },
    });
    const memberBrandLabels = Object.fromEntries(
        memberBrands.map((brand) => [brand.brand_id.toString(), brand.label]),
    );

    const bannedSellerIds = await getBannedSellerIds(session.user.id);
    const visibleItemWhere = {
        monitor_id: monitor.id,
        ...visibleSellerWhere(bannedSellerIds),
    };
    const visibleItemCount = await db.items.count({
        where: visibleItemWhere,
    });

    const toggleAction = toggleMonitorStatus.bind(
        null,
        monitor.id,
        monitor.status || "active",
    );
    const resumeState =
        monitor.status === "active"
            ? null
            : await getMonitorActivationState(
                  monitor.userId,
                  monitor.proxy_source,
              );
    const resumeBlocked = resumeState ? !resumeState.canActivate : false;
    const maintenanceEnabled = resumeState?.maintenanceEnabled ?? false;
    const deleteAction = deleteMonitor.bind(null, monitor.id);
    const categoryLabels = await getCategoryLabelsForRegion(
        monitor.catalog_ids,
        monitor.region,
    );
    const sizeLabels = await getSizeLabelsForRegion(
        monitor.size_id,
        monitor.region,
    );
    const metricsWindowStart = monitorRunMetricsWindowStart();
    const [runMetrics, savedItemsInWindow] = await Promise.all([
        loadMonitorRunMetrics(monitor.id, metricsWindowStart),
        db.items.count({
            where: {
                ...visibleItemWhere,
                found_at: { gte: metricsWindowStart },
            },
        }),
    ]);
    const failedCount = runMetrics.failedCount;
    const avgDuration =
        runMetrics.avgDurationMs === null
            ? null
            : Math.round(runMetrics.avgDurationMs);
    const successRate =
        runMetrics.totalChecks > 0
            ? Math.round(
                  (runMetrics.successCount / runMetrics.totalChecks) * 100,
              )
            : null;
    const lastError = runMetrics.lastError;
    const lastErrorCode = lastError
        ? inferProxyErrorCode(lastError, runMetrics.lastStatusCode ?? undefined)
        : null;

    return (
        <MonitorLiveProvider initialItemCount={visibleItemCount}>
            <div className="space-y-6">
                <div className="surface bg-card flex flex-col items-start justify-between gap-4 rounded-xl border p-4 md:flex-row md:items-center">
                    <div className="flex min-w-0 items-center gap-3">
                        <Link href="/dashboard">
                            <Button
                                variant="outline"
                                size="icon"
                                className="h-8 w-8"
                            >
                                <ArrowLeft className="h-4 w-4" />
                            </Button>
                        </Link>

                        <div className="min-w-0">
                            <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
                                <h1 className="min-w-0 text-2xl font-semibold tracking-tight">
                                    {monitor.name}
                                </h1>
                                {monitor.status === "active" ? (
                                    <ProxyHealthCard
                                        monitorId={monitor.id}
                                        className="shrink-0"
                                    />
                                ) : (
                                    <MonitorLifecycleStatus
                                        status={monitor.status ?? "paused"}
                                        className="shrink-0"
                                    />
                                )}
                            </div>

                            <div className="text-muted-foreground mt-1 flex flex-wrap items-center gap-3 text-sm">
                                {monitor.query && (
                                    <>
                                        <span>Keywords: {monitor.query}</span>
                                        <span className="text-muted-foreground/50">
                                            ·
                                        </span>
                                    </>
                                )}
                                <span>ID: {monitor.id}</span>
                                {monitor.price_max && (
                                    <>
                                        <span className="text-muted-foreground/50">
                                            ·
                                        </span>
                                        <span className="flex items-center gap-1">
                                            <Tag className="h-3 w-3" /> Max{" "}
                                            {monitor.price_max}{" "}
                                            {getRegionCurrencyCode(
                                                monitor.region,
                                            )}
                                        </span>
                                    </>
                                )}
                                <span className="text-muted-foreground/50">
                                    ·
                                </span>
                                <MonitorItemCount />
                                <span className="text-muted-foreground/50">
                                    ·
                                </span>
                                <span>{getRegionLabel(monitor.region)}</span>
                                <span className="text-muted-foreground/50">
                                    ·
                                </span>
                                <span className="flex items-center gap-1">
                                    <Timer className="h-3 w-3" />{" "}
                                    {formatQueryDelay(monitor.query_delay_ms)}
                                </span>
                                {monitor.quiet_hours_enabled && (
                                    <>
                                        <span className="text-muted-foreground/50">
                                            ·
                                        </span>
                                        <span
                                            className="flex items-center gap-1"
                                            title={monitor.quiet_hours_timezone}
                                        >
                                            <Clock3 className="h-3 w-3" />
                                            {formatQuietHours({
                                                enabled: true,
                                                startMinute:
                                                    monitor.quiet_hours_start_minute,
                                                endMinute:
                                                    monitor.quiet_hours_end_minute,
                                                mode:
                                                    monitor.quiet_hours_mode ===
                                                    "slow"
                                                        ? "slow"
                                                        : "pause",
                                                delayMs:
                                                    monitor.quiet_hours_delay_ms,
                                                timezone:
                                                    monitor.quiet_hours_timezone,
                                            })}
                                        </span>
                                    </>
                                )}
                                <span className="text-muted-foreground/50">
                                    ·
                                </span>
                                {monitor.proxy_source === "free" ? (
                                    <span className="flex items-center gap-1 text-emerald-600 dark:text-emerald-400">
                                        <Globe className="h-3 w-3" /> Free Proxy
                                        Pool
                                    </span>
                                ) : monitor.proxy_group ? (
                                    <span className="flex items-center gap-1">
                                        <Globe className="h-3 w-3" />{" "}
                                        {monitor.proxy_group.name}
                                    </span>
                                ) : (
                                    <span className="flex items-center gap-1 text-amber-600 dark:text-amber-500">
                                        <Zap className="h-3 w-3" /> Server
                                        Proxies
                                    </span>
                                )}
                            </div>

                            {(monitor.catalog_ids ||
                                monitor.brand_ids ||
                                monitor.color_ids ||
                                monitor.status_ids ||
                                monitor.video_game_platform_ids ||
                                monitor.size_id ||
                                monitor.allowed_countries ||
                                (monitor.min_seller_rating != null &&
                                    monitor.min_seller_rating_count !=
                                        null)) && (
                                <div className="mt-2 flex flex-wrap gap-1">
                                    {monitor.allowed_countries && (
                                        <span
                                            className="inline-flex items-center rounded-md border border-emerald-200 bg-emerald-50 px-1.5 py-0.5 text-[10px] font-medium text-emerald-700 dark:border-emerald-500/20 dark:bg-emerald-500/10 dark:text-emerald-400"
                                            title={`Only items from: ${monitor.allowed_countries}`}
                                        >
                                            {getRegionFlags(
                                                monitor.allowed_countries,
                                            ).join(" ")}
                                        </span>
                                    )}
                                    {monitor.min_seller_rating != null &&
                                        monitor.min_seller_rating_count !=
                                            null && (
                                            <span
                                                className="inline-flex items-center gap-1 rounded-md border border-amber-300 bg-amber-50 px-1.5 py-0.5 text-[10px] font-semibold text-amber-800 dark:border-amber-500/25 dark:bg-amber-500/10 dark:text-amber-300"
                                                title="Unrated or unavailable sellers are excluded"
                                            >
                                                ★ ≥{" "}
                                                {monitor.min_seller_rating.toFixed(
                                                    1,
                                                )}{" "}
                                                ·{" "}
                                                {
                                                    monitor.min_seller_rating_count
                                                }
                                                + ratings
                                            </span>
                                        )}
                                    {categoryLabels.map((label) => (
                                        <span
                                            key={`cat-${label}`}
                                            className="inline-flex items-center rounded-md border border-violet-200 bg-violet-50 px-1.5 py-0.5 text-[10px] font-medium text-violet-700 dark:border-violet-500/20 dark:bg-violet-500/10 dark:text-violet-400"
                                        >
                                            {label}
                                        </span>
                                    ))}
                                    {monitor.brand_ids &&
                                        getBrandLabels(
                                            monitor.brand_ids,
                                            memberBrandLabels,
                                        ).map((label) => (
                                            <span
                                                key={`brand-${label}`}
                                                className="inline-flex items-center rounded-md border border-blue-200 bg-blue-50 px-1.5 py-0.5 text-[10px] font-medium text-blue-700 dark:border-blue-500/20 dark:bg-blue-500/10 dark:text-blue-400"
                                            >
                                                {label}
                                            </span>
                                        ))}
                                    {monitor.color_ids &&
                                        getColorLabels(monitor.color_ids).map(
                                            (label) => (
                                                <span
                                                    key={`color-${label}`}
                                                    className="inline-flex items-center rounded-md border border-pink-200 bg-pink-50 px-1.5 py-0.5 text-[10px] font-medium text-pink-700 dark:border-pink-500/20 dark:bg-pink-500/10 dark:text-pink-400"
                                                >
                                                    {label}
                                                </span>
                                            ),
                                        )}
                                    {monitor.status_ids &&
                                        getStatusLabels(
                                            monitor.status_ids,
                                            getStatusLocaleForRegionCodes(
                                                monitor.allowed_countries,
                                                monitor.region,
                                            ),
                                        ).map((label) => (
                                            <span
                                                key={`status-${label}`}
                                                className="inline-flex items-center rounded-md border border-cyan-200 bg-cyan-50 px-1.5 py-0.5 text-[10px] font-medium text-cyan-700 dark:border-cyan-500/20 dark:bg-cyan-500/10 dark:text-cyan-400"
                                                title={label}
                                            >
                                                {label}
                                            </span>
                                        ))}
                                    {monitor.video_game_platform_ids &&
                                        getVideoGamePlatformLabels(
                                            monitor.video_game_platform_ids,
                                        ).map((label) => (
                                            <span
                                                key={`platform-${label}`}
                                                className="inline-flex items-center rounded-md border border-indigo-200 bg-indigo-50 px-1.5 py-0.5 text-[10px] font-medium text-indigo-700 dark:border-indigo-500/20 dark:bg-indigo-500/10 dark:text-indigo-400"
                                            >
                                                {label}
                                            </span>
                                        ))}
                                    {monitor.size_id &&
                                        sizeLabels.map((label, index) => (
                                            <span
                                                key={`size-${monitor.id}-${index}`}
                                                className="inline-flex items-center rounded-md border border-amber-200 bg-amber-50 px-1.5 py-0.5 text-[10px] font-medium text-amber-700 dark:border-amber-500/20 dark:bg-amber-500/10 dark:text-amber-400"
                                            >
                                                {label}
                                            </span>
                                        ))}
                                </div>
                            )}
                        </div>
                    </div>

                    <div className="flex shrink-0 flex-wrap items-center gap-2">
                        <AccountAutomations
                            monitorId={monitor.id}
                            monitorName={monitor.name}
                            monitorActive={monitor.status === "active"}
                            pausedUntil={automationPauseUntil}
                            currency={getRegionCurrencyCode(monitor.region)}
                            offer={automationSettings("offer")}
                            message={automationSettings("message")}
                            offerAvailable={
                                matchingAccount && offerAccess.allowed
                            }
                            messageAvailable={
                                matchingAccount && messageAccess.allowed
                            }
                            attempts={automationAttempts.map((attempt) => ({
                                id: attempt.id.toString(),
                                itemId: attempt.item_id.toString(),
                                kind: attempt.kind,
                                status: attempt.status,
                                reason: attempt.reason,
                                createdAt: attempt.created_at.toISOString(),
                            }))}
                        />
                        <Link href={`/monitors/${monitor.id}/edit`}>
                            <Button
                                variant="outline"
                                size="sm"
                                className="text-muted-foreground border-border hover:bg-muted h-8 text-xs font-medium"
                            >
                                <Pencil className="mr-1.5 h-3.5 w-3.5" /> Edit
                            </Button>
                        </Link>

                        <form action={toggleAction}>
                            <Button
                                variant="outline"
                                size="sm"
                                disabled={resumeBlocked}
                                title={
                                    resumeBlocked && resumeState
                                        ? monitorActivationErrorMessage(
                                              resumeState,
                                              monitor.proxy_source,
                                          )
                                        : undefined
                                }
                                className={`h-8 text-xs font-medium ${
                                    monitor.status === "active"
                                        ? "border-amber-200 text-amber-600 hover:bg-amber-50 dark:border-amber-500/20 dark:text-amber-500 dark:hover:bg-amber-500/10"
                                        : "border-emerald-200 text-emerald-600 hover:bg-emerald-50 dark:border-emerald-500/20 dark:text-emerald-400 dark:hover:bg-emerald-500/10"
                                }`}
                            >
                                {monitor.status === "active" ? (
                                    <>
                                        <PauseCircle className="mr-1.5 h-3.5 w-3.5" />{" "}
                                        Pause
                                    </>
                                ) : (
                                    <>
                                        <PlayCircle className="mr-1.5 h-3.5 w-3.5" />{" "}
                                        {maintenanceEnabled
                                            ? "Paused for maintenance"
                                            : "Resume"}
                                    </>
                                )}
                            </Button>
                        </form>

                        <form action={deleteAction}>
                            <Button
                                variant="outline"
                                size="sm"
                                className="h-8 border-red-200 text-xs font-medium text-red-500 hover:bg-red-50 hover:text-red-600 dark:border-red-500/20 dark:text-red-400 dark:hover:bg-red-500/10 dark:hover:text-red-300"
                            >
                                <Trash2 className="mr-1.5 h-3.5 w-3.5" /> Delete
                            </Button>
                        </form>
                    </div>
                </div>

                {monitor.demo_expires_at && (
                    <DemoMonitorLease
                        monitorId={monitor.id}
                        initialExpiresAt={monitor.demo_expires_at.toISOString()}
                        initialStatus={monitor.status ?? "paused"}
                        initialNow={new Date().toISOString()}
                        maintenanceEnabled={maintenanceEnabled}
                    />
                )}

                <div>
                    <div className="mb-4 flex items-center justify-between gap-3">
                        <h2 className="text-lg font-semibold">
                            Latest Results
                        </h2>
                        <MonitorMetricsDialog
                            monitorId={monitor.id}
                            initialMetrics={{
                                recentChecks: runMetrics.totalChecks,
                                successRate,
                                avgDurationMs: avgDuration,
                                newItems: savedItemsInWindow,
                                failedChecks: failedCount,
                                lastError,
                                lastErrorCode,
                            }}
                        />
                    </div>
                    <LiveFeed monitorId={monitor.id} />
                </div>
            </div>
        </MonitorLiveProvider>
    );
}
