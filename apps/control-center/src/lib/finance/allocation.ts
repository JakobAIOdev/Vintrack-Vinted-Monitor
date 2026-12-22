/**
 * Splits a total in minor units across shares in proportion to their weights,
 * using the largest-remainder method so the parts always add up to the total.
 * Zero or missing weights fall back to an even split.
 */
export function allocate(total: number, weights: readonly number[]) {
    const count = weights.length;
    if (count === 0) return [];
    if (!Number.isSafeInteger(total) || total < 0) {
        throw new RangeError("total must be a non-negative integer");
    }
    const cleaned = weights.map((weight) =>
        Number.isFinite(weight) && weight > 0 ? weight : 0,
    );
    const weightSum = cleaned.reduce((sum, weight) => sum + weight, 0);
    const effective = weightSum > 0 ? cleaned : cleaned.map(() => 1);
    const effectiveSum = weightSum > 0 ? weightSum : count;

    const exact = effective.map((weight) => (total * weight) / effectiveSum);
    const parts = exact.map(Math.floor);
    let remainder = total - parts.reduce((sum, part) => sum + part, 0);
    const order = exact
        .map((value, index) => ({ index, fraction: value - Math.floor(value) }))
        .sort((a, b) => b.fraction - a.fraction || a.index - b.index);
    for (let i = 0; remainder > 0; i = (i + 1) % count) {
        parts[order[i].index] += 1;
        remainder -= 1;
    }
    return parts;
}
