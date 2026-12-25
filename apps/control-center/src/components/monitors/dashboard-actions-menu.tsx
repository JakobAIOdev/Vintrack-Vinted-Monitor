"use client";

import { useRef } from "react";
import {
    Ellipsis,
    ListChecks,
    PlayCircle,
    Settings,
    StopCircle,
} from "lucide-react";
import { DropdownMenu } from "radix-ui";
import { Button } from "@/components/ui/button";

const itemClassName =
    "data-[highlighted]:bg-accent flex min-h-10 cursor-pointer items-center gap-2.5 rounded-lg px-2.5 py-2 text-sm outline-none";

/** Phone-only home for the dashboard actions that are buttons from `sm` up. */
export function DashboardActionsMenu({
    onStartAll,
    onStopAll,
    onSelectMonitors,
    onOpenSettings,
}: {
    onStartAll?: () => void;
    onStopAll?: () => void;
    onSelectMonitors?: () => void;
    onOpenSettings: () => void;
}) {
    const openingSettings = useRef(false);
    const trigger = useRef<HTMLButtonElement>(null);

    return (
        <DropdownMenu.Root>
            <DropdownMenu.Trigger asChild>
                <Button
                    ref={trigger}
                    type="button"
                    variant="outline"
                    size="icon-sm"
                    aria-label="Monitor actions"
                    className="sm:hidden"
                >
                    <Ellipsis className="size-4" />
                </Button>
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
                <DropdownMenu.Content
                    align="end"
                    sideOffset={6}
                    collisionPadding={12}
                    onCloseAutoFocus={(event) => {
                        if (!openingSettings.current) return;
                        openingSettings.current = false;
                        // Focus the trigger before the dialog opens, so
                        // closing the dialog returns focus to it.
                        event.preventDefault();
                        trigger.current?.focus();
                        onOpenSettings();
                    }}
                    className="dashboard-popover bg-popover text-popover-foreground z-50 min-w-52 rounded-xl border p-1 shadow-lg"
                >
                    {onStartAll && (
                        <DropdownMenu.Item
                            onSelect={onStartAll}
                            className={itemClassName}
                        >
                            <PlayCircle className="size-4 text-emerald-600 dark:text-emerald-400" />
                            Start all
                        </DropdownMenu.Item>
                    )}
                    {onStopAll && (
                        <DropdownMenu.Item
                            onSelect={onStopAll}
                            className={itemClassName}
                        >
                            <StopCircle className="size-4 text-red-600 dark:text-red-400" />
                            Stop all
                        </DropdownMenu.Item>
                    )}
                    {onSelectMonitors && (
                        <DropdownMenu.Item
                            onSelect={onSelectMonitors}
                            className={itemClassName}
                        >
                            <ListChecks className="text-muted-foreground size-4" />
                            Select monitors
                        </DropdownMenu.Item>
                    )}
                    {(onStartAll || onStopAll || onSelectMonitors) && (
                        <DropdownMenu.Separator className="bg-border my-1 h-px" />
                    )}
                    <DropdownMenu.Item
                        onSelect={() => {
                            openingSettings.current = true;
                        }}
                        className={itemClassName}
                    >
                        <Settings className="text-muted-foreground size-4" />
                        Dashboard settings
                    </DropdownMenu.Item>
                </DropdownMenu.Content>
            </DropdownMenu.Portal>
        </DropdownMenu.Root>
    );
}
