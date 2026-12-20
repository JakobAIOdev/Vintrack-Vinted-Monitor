import { ImageResponse } from "next/og";

const BACKGROUND = "#09090b";
const FOREGROUND = "#fafafa";

/**
 * Renders the Vintrack "V" mark as a square PNG. Maskable icons fill the
 * whole canvas so launchers can crop them; the mark already sits inside the
 * maskable safe zone.
 */
export function renderAppIcon(size: number, { maskable = false } = {}) {
    return new ImageResponse(
        <svg
            xmlns="http://www.w3.org/2000/svg"
            viewBox="0 0 64 64"
            width={size}
            height={size}
        >
            <rect
                width="64"
                height="64"
                rx={maskable ? 0 : 14}
                fill={BACKGROUND}
            />
            <path d="M16 15h10l6 23 6-23h10L38 49H26L16 15Z" fill={FOREGROUND} />
        </svg>,
        { width: size, height: size },
    );
}
