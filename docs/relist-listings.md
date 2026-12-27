# Relist Listings

Relisting deletes one of your own live listings on Vinted and uploads it again
as a new listing, so it appears among the newest items again.

The feature is off by default. An administrator enables **Relist Listings** in
the admin feature settings. It requires **Your Listings** and a linked Vinted
account.

Relisting runs in your browser: it needs the connected Vintrack extension (0.4.6
or later) and a Vinted tab in the same browser, signed in to the linked account.
The delete and the upload are sent from that tab, as if you had made them on
Vinted yourself.

## Relist a listing

1. Open **Your Listings**.
2. Choose **Relist** beside a live listing. Drafts and sold, reserved or hidden
   listings cannot be relisted. Vintrack confirms the listing among the first
   1,000 listings of your wardrobe.
3. Optionally change the price: type a new one, or choose **−5 %** to
   **−20 %** to lower the current price. **Reset** restores it.
4. Read the confirmation and choose **Delete and relist**.

The new price is saved together with the listing before anything is deleted,
so a retry uploads the listing with the same price.

Vintrack first saves the listing's details and photos. Only then does your
Vinted tab delete the listing and upload it again. Keep Vintrack open until the
relist finishes. The original is always deleted
before the new upload, so your account never holds the same listing twice.

## Relist directly on Vinted

With extension 0.4.7 or later you can also start a relist on Vinted itself. The
extension adds a **Relist** button to every listing in your own wardrobe and a
**Relist with Vintrack** button to the page of each of your own listings. The
buttons only appear on the Vinted site of the linked account, and only while
**Relist Listings** is enabled for you.

1. Open your wardrobe or one of your listings on Vinted.
2. Choose **Relist**, optionally change the price, and choose **Delete and
   relist**. Nothing is sent before you confirm.
3. Keep the tab open until the dialog reports the result. The delete and the
   upload run in that tab.

The same limits apply as in Vintrack. If a relist stops, the dialog offers
**Retry**, and your wardrobe shows it under **Unfinished relists** the next time
you open it. It also stays listed under **Unfinished relists** in Vintrack.

To hide the buttons, turn off **Relist button** in the extension's **On Vinted**
tab.

## What you lose

The new listing starts with no likes, views or chats. Likes, views and chats of
the old listing do not carry over.

Vinted may restrict accounts that relist often. Vintrack allows 20 relists per
linked account per day, one per minute, and at most five unfinished relists.

## Unfinished relists

If a relist stops, it appears under **Unfinished relists** with the reason:

- **Still live on Vinted:** nothing was deleted. Choose **Retry**, or
  **Discard** to drop the saved copy.
- **Deleted on Vinted, not uploaded again yet:** the listing and its photos stay
  saved in Vintrack. Choose **Retry** to upload it. It cannot be discarded.

If Vinted asks for a security check, the relist stops. Vintrack does not solve
security checks: open Vinted in the same browser, complete the check there,
then choose **Retry**. If an upload may already have succeeded,
**Retry** checks your newest listings first so the listing is not uploaded
twice.

Saved photos are removed when the relist completes or is discarded.
