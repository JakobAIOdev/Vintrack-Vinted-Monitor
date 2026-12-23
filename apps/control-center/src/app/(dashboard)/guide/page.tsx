import { auth } from "@/auth";
import { getFeatureCapabilities } from "@/lib/features.server";
import { GuideContent, GuideHeader } from "@/components/guides/guide-content";
import { GUIDE_TOPICS } from "@/lib/guides";

export default async function GuidePage() {
    const topic = GUIDE_TOPICS[0];
    const session = await auth();
    const features = await getFeatureCapabilities(session?.user?.role);
    return (
        <div className="mx-auto max-w-6xl space-y-7">
            <GuideHeader placement="app" topic={topic} />
            <GuideContent placement="app" topic={topic} features={features} />
        </div>
    );
}
