# Finance

Finance is a ledger for resellers. It keeps your purchases, inventory, sales
and expenses together and works out profit, margin, return on cost and slow
movers. It works without a linked Vinted account; with one, it can also suggest
sales from your own Vinted listings.

The feature is on by default for every role. An administrator can turn it off
or limit it to roles under **Finance** in the admin feature settings. Turning it
off hides the pages and blocks the actions and exports; recorded data is kept.

## Purchases and inventory

Every item starts with a purchase. The purchase total (price, buyer protection,
shipping and other costs) becomes the item's cost.

- **Add to Finance** on feed cards, Liked Items and Checkout Links opens the
  purchase form with the listing's title, photo, price and buyer protection.
- **Add purchase** (shortcut **N** on any Finance page) accepts a pasted Vinted
  link. Details are filled in only from listings your own monitors already
  found; Vintrack sends no request to Vinted for this.
- **Bundles**: add several items to one purchase. The total is split evenly or
  by each item's expected price, and the parts always add up to the total.

Each item gets an SKU such as `VT-0042`, and can carry a storage location, tags
and notes. Statuses are *In stock*, *Listed*, *Reserved*, *Sold*, *Kept* and
*Written off*. *Sold* is only set by recording a sale.

## Sales

Choose **Mark as sold** on an item, or select several items and choose **Sell
together**. Enter the sale price, any shipping the buyer paid to you, the
platform fee and your own shipping and packaging costs. The form shows the
profit, margin and return on cost before you save.

The platform fee is filled in from the fee settings in **Finance → Settings**.
The shipped values are starting points only; fees depend on the country and the
seller account, so compare them with a real payout.

A sale is either *Awaiting payout* or *Paid out*. Marking it as *Returned* or
*Cancelled* removes it from all figures and puts its items back into inventory.

## Expenses

Record packaging, shipping supplies, bumps, subscriptions and travel under
**Expenses**. Expenses reduce net profit on the day they were paid. An expense
booked against an item also lowers that item's flip profit.

## Overview and reports

**Overview** shows the chosen period (7 or 30 days, this or last month, this
year, all time or a custom range) with a comparison to the previous period:

- net profit, revenue, margin and capital tied up in stock;
- revenue and profit per day, week or month;
- average days to sell, sell-through, profit per sale and sale costs;
- best flips, slow movers, and profit by brand and platform;
- progress towards the monthly profit goal from Settings.

**Reports** shows a year month by month, profit by platform, expenses by
category, and a DAC7 counter per platform. EU platforms report sellers who reach
30 sales or 2,000 EUR in a calendar year. The counter only uses the sales you
recorded and is not tax advice.

All figures are per currency. Vintrack never converts between currencies; if
you buy or sell in more than one, choose the currency at the top of the page.
Days are counted in the time zone set in Finance settings.

## Suggestions from your Vinted listings

With a linked Vinted account and **Your Listings** enabled, Finance reads your
own listings when you open Overview, at most every 15 minutes, and up to 300
listings. **Check now** reads them again on request. Vintrack only reads; it
never changes a listing.

Overview then suggests:

- **Record sale** when a listing linked to an item has sold (or closed);
- **Link** when a listing has the same title as an item in stock;
- **Add** for a live listing that is not in your inventory yet.

Nothing is booked automatically, and a hidden suggestion does not come back.
Turn the automatic check off in Finance settings.

## Export and import

**Reports → Export** downloads sales, items, purchases or expenses as CSV for a
year. Text that a spreadsheet would treat as a formula is escaped.

**Reports → Import** reads a CSV file (up to 900 KB and 2,000 rows) with one row
per item. Choose which column holds each value; common German and English
column names such as *Titel*, *EK*, *VK*, *Kaufdatum* or *Verkaufsdatum* are
recognised. Rows with a sale price are imported as sold. Rows that cannot be
read are listed and skipped.

## Privacy

Finance data belongs to your Vintrack account and is deleted with it. It is not
shared with Vinted or other members.
