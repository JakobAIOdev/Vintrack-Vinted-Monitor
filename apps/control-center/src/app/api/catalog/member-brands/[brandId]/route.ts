import { rejectForeignOrigin } from "@/lib/request-origin.server";
import { guardApiFeature } from "@/lib/features.server";
import { auth } from "@/auth";
import { db } from "@/lib/db";
import { isValidMemberBrandId } from "@/lib/member-brands.server";
import { NextResponse } from "next/server";

export async function DELETE(
    _req: Request,
    { params }: { params: Promise<{ brandId: string }> },
) {
    const foreignOrigin = await rejectForeignOrigin();
    if (foreignOrigin) return foreignOrigin;
    const session = await auth();
    if (!session?.user?.id) {
        return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
    }

    const featureDenied = await guardApiFeature(
        session.user.id,
        "your_listings",
    );
    if (featureDenied) return featureDenied;

    const { brandId } = await params;
    if (!isValidMemberBrandId(brandId)) {
        return NextResponse.json(
            { error: "Invalid brand ID" },
            { status: 400 },
        );
    }

    await db.member_brands.updateMany({
        where: {
            userId: session.user.id,
            brand_id: BigInt(brandId),
        },
        data: { active: false },
    });

    return NextResponse.json({ success: true });
}
