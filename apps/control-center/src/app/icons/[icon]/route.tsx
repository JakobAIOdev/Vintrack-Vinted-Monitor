import { renderAppIcon } from "@/lib/app-icon";

const ICONS = {
    "icon-192.png": { size: 192, maskable: false },
    "icon-512.png": { size: 512, maskable: false },
    "maskable-512.png": { size: 512, maskable: true },
} as const;

type IconName = keyof typeof ICONS;

export const dynamicParams = false;

export function generateStaticParams() {
    return Object.keys(ICONS).map((icon) => ({ icon }));
}

export async function GET(
    _request: Request,
    { params }: { params: Promise<{ icon: string }> },
) {
    const { icon } = await params;
    const spec = ICONS[icon as IconName];

    if (!spec) {
        return new Response("Not found", { status: 404 });
    }

    return renderAppIcon(spec.size, { maskable: spec.maskable });
}
