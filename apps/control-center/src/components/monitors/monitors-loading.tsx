import { Skeleton } from "@/components/ui/skeleton";

export function MonitorsLoading() {
    return (
        <div
            role="status"
            aria-label="Loading your monitors"
            className="space-y-4"
        >
            <div className="space-y-2" aria-hidden="true">
                <div className="flex flex-wrap items-center justify-between gap-3">
                    <Skeleton className="h-8 w-40 max-w-full sm:w-48" />
                    <Skeleton className="h-8 w-28 sm:w-64" />
                </div>
                <div className="flex flex-wrap justify-between gap-x-6 gap-y-1.5">
                    <Skeleton className="h-4 w-80 max-w-full" />
                    <Skeleton className="hidden h-4 w-72 max-w-full sm:block" />
                </div>
            </div>
            <div className="space-y-3" aria-hidden="true">
                <div className="flex items-center justify-between gap-2">
                    <Skeleton className="size-10 md:h-[2.375rem] md:max-w-md md:flex-1" />
                    <Skeleton className="h-[2.375rem] w-64" />
                </div>
                <Skeleton className="hidden h-7 w-full sm:block" />
            </div>
            <div
                className="grid grid-cols-1 gap-3 min-[1380px]:grid-cols-3 sm:gap-4 md:grid-cols-2"
                aria-hidden="true"
            >
                {Array.from({ length: 6 }, (_, index) => (
                    <div
                        key={index}
                        className="bg-card space-y-5 rounded-lg border p-4"
                    >
                        <div className="flex justify-between gap-4">
                            <Skeleton className="h-5 w-40" />
                            <Skeleton className="h-5 w-14" />
                        </div>
                        <Skeleton className="h-4 w-3/4" />
                        <div className="flex gap-2">
                            <Skeleton className="h-6 w-20" />
                            <Skeleton className="h-6 w-16" />
                        </div>
                        <div className="flex justify-between border-t pt-4">
                            <Skeleton className="h-8 w-20" />
                            <Skeleton className="h-8 w-28" />
                        </div>
                    </div>
                ))}
            </div>
        </div>
    );
}
