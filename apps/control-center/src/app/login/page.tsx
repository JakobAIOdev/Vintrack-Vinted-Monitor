import { LogoMark } from "@/components/logo-mark";
import { auth, githubAuthConfigured, signIn } from "@/auth";
import { ThemeToggle } from "@/components/theme-toggle";
import { Button } from "@/components/ui/button";
import { ArrowRight, Github, KeyRound } from "lucide-react";
import type { Metadata } from "next";
import Link from "next/link";
import { redirect } from "next/navigation";
import { oidcConfigured, oidcName } from "@/lib/auth-provider";
import { checkoutReturnPath } from "@/lib/checkout";

export const metadata: Metadata = {
    title: "Login | Vintrack",
    description: "Sign in to access the Vintrack dashboard.",
    robots: {
        index: false,
        follow: false,
    },
};

async function signInWithDiscord(returnTo: string) {
    "use server";

    await signIn("discord", { redirectTo: checkoutReturnPath(returnTo) });
}

async function signInWithOidc(returnTo: string) {
    "use server";

    await signIn("oidc", { redirectTo: checkoutReturnPath(returnTo) });
}

export default async function LoginPage({
    searchParams,
}: {
    searchParams?: Promise<{ error?: string; returnTo?: string | string[] }>;
}) {
    const session = await auth();
    const query = await searchParams;
    const error = query?.error;
    const returnTo = checkoutReturnPath(query?.returnTo);

    if (session?.user && error) {
        redirect(
            `/account?connection=github&github=error&reason=${encodeURIComponent(error)}`,
        );
    }
    if (session?.user) {
        redirect(returnTo);
    }

    return (
        <div className="auth-background text-foreground relative min-h-screen overflow-hidden">
            <header className="mx-auto flex w-full max-w-7xl items-center justify-between px-6 py-6 sm:px-8">
                <Link href="/" className="flex items-center gap-3">
                    <LogoMark className="size-8 rounded-lg text-sm shadow-none" />
                    <div>
                        <p className="text-foreground text-[15px] font-semibold">
                            Vintrack
                        </p>
                        <p className="text-muted-foreground text-xs">
                            Vinted monitoring control center
                        </p>
                    </div>
                </Link>

                <ThemeToggle compact />
            </header>

            <main className="mx-auto flex min-h-[calc(100svh-88px)] max-w-lg items-center px-4 pb-14 sm:px-6">
                <section className="auth-panel bg-card w-full rounded-2xl border p-6 shadow-xl shadow-slate-950/5 sm:p-9">
                    <LogoMark className="mb-6 size-11 rounded-lg text-lg" />
                    <h1 className="text-3xl font-semibold tracking-tight text-balance">
                        Sign in to your Vinted monitors
                    </h1>
                    <div className="mt-4 space-y-5">
                        {error ? (
                            <div
                                role="alert"
                                className="rounded-xl border border-red-500/25 bg-red-500/10 px-4 py-3 text-sm leading-6 text-red-700 dark:text-red-300"
                            >
                                {error === "AccessDenied"
                                    ? "This account is not allowed to access this instance. Contact the instance administrator."
                                    : error === "OAuthAccountNotLinked"
                                      ? "That GitHub account cannot be used to sign in. Sign in with your usual provider below, then connect GitHub from Account. Accounts are never merged by email automatically."
                                      : "Authentication could not be completed. Please try again or use your existing login provider."}
                            </div>
                        ) : null}
                        <p className="text-muted-foreground text-sm leading-7">
                            {oidcConfigured
                                ? `Continue with ${oidcName} to access your live feed, searches and alerts.`
                                : "Continue with Discord to access your live feed, searches and alerts."}
                        </p>

                        {oidcConfigured ? (
                            <form action={signInWithOidc.bind(null, returnTo)}>
                                <Button
                                    type="submit"
                                    size="lg"
                                    className="h-11 w-full justify-between rounded-lg px-4 text-sm font-medium"
                                >
                                    <span className="flex items-center gap-3">
                                        <span className="bg-background/20 flex h-7 w-7 items-center justify-center rounded-md">
                                            <KeyRound className="h-4 w-4" />
                                        </span>
                                        Continue with {oidcName}
                                    </span>
                                    <ArrowRight className="h-4 w-4" />
                                </Button>
                            </form>
                        ) : (
                            <form
                                action={signInWithDiscord.bind(null, returnTo)}
                            >
                                <Button
                                    type="submit"
                                    size="lg"
                                    className="h-11 w-full justify-between rounded-lg px-4 text-sm font-medium"
                                >
                                    <span className="flex items-center gap-3">
                                        <span className="bg-background/20 flex h-7 w-7 items-center justify-center rounded-md">
                                            <svg
                                                aria-hidden="true"
                                                viewBox="0 0 24 24"
                                                className="h-4 w-4 fill-current"
                                            >
                                                <path d="M20.317 4.369A19.791 19.791 0 0 0 15.558 3c-.206.375-.444.88-.608 1.275a18.27 18.27 0 0 0-5.9 0A12.6 12.6 0 0 0 8.442 3a19.736 19.736 0 0 0-4.76 1.369C.676 8.875-.142 13.27.267 17.602A19.94 19.94 0 0 0 6.13 20.67c.472-.645.892-1.327 1.255-2.043-.688-.26-1.344-.58-1.964-.95.164-.12.325-.245.48-.375 3.788 1.775 7.904 1.775 11.648 0 .158.13.32.255.48.375-.62.372-1.278.69-1.967.95.364.716.784 1.398 1.255 2.043a19.904 19.904 0 0 0 5.864-3.069c.48-5.025-.82-9.38-2.864-13.233ZM8.02 14.928c-1.14 0-2.074-1.046-2.074-2.33 0-1.285.915-2.331 2.074-2.331 1.168 0 2.093 1.055 2.074 2.33 0 1.285-.916 2.331-2.074 2.331Zm7.958 0c-1.14 0-2.073-1.046-2.073-2.33 0-1.285.915-2.331 2.073-2.331 1.169 0 2.094 1.055 2.074 2.33 0 1.285-.905 2.331-2.074 2.331Z" />
                                            </svg>
                                        </span>
                                        Continue with Discord
                                    </span>
                                    <ArrowRight className="h-4 w-4" />
                                </Button>
                            </form>
                        )}

                        {githubAuthConfigured ? (
                            <p className="text-muted-foreground border-border/70 flex items-start gap-2.5 border-t pt-4 text-xs leading-5">
                                <Github className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                                <span>
                                    GitHub is not a login method. Sign in above,
                                    then connect GitHub from{" "}
                                    <strong className="text-foreground font-medium">
                                        Account
                                    </strong>{" "}
                                    to unlock the Free Proxy Pool rewards.
                                </span>
                            </p>
                        ) : null}
                    </div>

                    <Link
                        href="/guides"
                        className="ui-icon-shift text-muted-foreground hover:text-foreground mt-6 flex items-center justify-between gap-2 border-t pt-5 text-sm"
                    >
                        New to Vintrack? Read the guides{" "}
                        <ArrowRight className="size-4" />
                    </Link>
                </section>
            </main>
        </div>
    );
}
