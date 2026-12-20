import { renderAppIcon } from "@/lib/app-icon";

export const size = {
    width: 180,
    height: 180,
};

export const contentType = "image/png";

export default function AppleIcon() {
    // iOS rounds the corners itself, so the icon must be full bleed.
    return renderAppIcon(size.width, { maskable: true });
}
