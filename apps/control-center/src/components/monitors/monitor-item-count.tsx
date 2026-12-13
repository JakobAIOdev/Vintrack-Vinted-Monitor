"use client";

import { useMonitorLiveContext } from "@/components/monitors/monitor-live-context";

export function MonitorItemCount() {
    const { itemCount } = useMonitorLiveContext();

    return (
        <span key={itemCount} className="number-pop inline-block tabular-nums">
            {itemCount.toLocaleString()} items
        </span>
    );
}
