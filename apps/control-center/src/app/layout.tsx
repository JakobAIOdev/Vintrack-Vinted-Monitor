import type { Metadata, Viewport } from "next";
import { Inter } from "next/font/google";
import "./globals.css";
import { Toaster } from "@/components/ui/sonner";
import { ThemeProvider } from "@/components/theme-provider";
import { CheckoutRiskDialog } from "@/components/checkout/checkout-risk-dialog";
import { ServiceWorkerRegistration } from "@/components/pwa/service-worker-registration";

const inter = Inter({ subsets: ["latin"] });

export const metadata: Metadata = {
    metadataBase: new URL("http://localhost:3000"),
    title: "Vintrack",
    description: "Open-source Vinted monitoring and fast listing alerts.",
    robots: {
        index: false,
        follow: false,
    },
    applicationName: "Vintrack",
    appleWebApp: {
        capable: true,
        title: "Vintrack",
        statusBarStyle: "default",
    },
};

export const viewport: Viewport = {
    width: "device-width",
    initialScale: 1,
    viewportFit: "cover",
    themeColor: [
        { media: "(prefers-color-scheme: light)", color: "#ffffff" },
        { media: "(prefers-color-scheme: dark)", color: "#09090b" },
    ],
};

export default function RootLayout({
    children,
}: Readonly<{
    children: React.ReactNode;
}>) {
    return (
        <html lang="en" suppressHydrationWarning>
            <body className={`${inter.className} min-h-screen antialiased`}>
                <ThemeProvider>
                    {children}
                    <CheckoutRiskDialog />
                    <Toaster position="top-right" richColors />
                    <ServiceWorkerRegistration />
                </ThemeProvider>
            </body>
        </html>
    );
}
