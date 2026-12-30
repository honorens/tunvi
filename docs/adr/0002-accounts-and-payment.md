# ADR 0002: Accounts, payment and device limits

Status: proposed direction for a paid service; **nothing here is implemented**.

## Question

Tunvi connects people to their own server. A paid service would add servers in
several countries that we run. How does a payment turn into servers in the app,
and how is the number of devices limited, without weakening privacy?

## Decision

**One app.** Keep the current app for own servers, and add the service as one more
source of servers. A second paid app would split updates, reviews and signing keys,
and a preset list inside an app is neither secret nor revocable: everybody would
extract and share the same credentials.

**A random account number is the only identity.** As at Mullvad, the server creates a
16-digit number; there is no email, name or password. The app accepts it with the same
digit field that imports a connection today. The number is a secret, so:

- generate it from a cryptographic source, store only a keyed hash (HMAC with a key outside the
  database), and limit attempts per address and globally. 10^16 values allow no useful guessing then;
- show it once with the advice to write it down, and allow replacing it while signed in.
  There is no recovery without it; say so before the payment.

**A device has its own key, the account only pays.** The app signs in once with the number:

```text
 app                                 account API                     VPN servers
  │  number + new device public key      │                                │
  ├─────────────────────────────────────▶│ checks paid time, device limit │
  │  device token, signed server list    │   adds or removes the          │
  │◀─────────────────────────────────────┤   credential of the device ───▶│
  │  connect with the device's own VLESS credential                       │
  ├──────────────────────────────────────────────────────────────────────▶│
```

- The device proves its key for each request, gets a short-lived token, and keeps both in the
  same encrypted vault as the server list. The number itself does not stay on the device.
- The list is signed with an offline key that the app contains, and holds the country, number and
  parameters of each server. Names already follow the template `NL-2`, so the list needs no new UI.
  The app refreshes it through the tunnel, and the last list still works if the API is blocked.
- Every device gets its own UUID on each server, never a shared one. Revoking a device or an
  expired account then affects nobody else.

## Limiting devices

| Way | Assessment |
|---|---|
| **Registered devices**, for example five | Recommended. The limit is checked once, when a key is added. It needs no record of who is online. The account page lists devices by a random name such as *brave otter* and removes them. |
| Simultaneous connections | Optional second step. All servers would have to report live sessions to one place, which creates exactly the activity data that a VPN should not have. If sharing becomes a problem, let each server accept one session per device credential, in memory only. |
| Hardware identifiers, IP addresses | Rejected: they identify people, change often, and are easy to forge. |

Xray can add and remove users through its API without a restart. A small agent on
every server should pull signed changes, so that no server exposes a management port and none
knows account numbers.

## Payment

The ledger knows *account hash → paid until*, the payment provider knows *payment → person*.
Keep them apart: the only link is a random reference, deleted once a refund is no longer possible.

| Channel | Use |
|---|---|
| Vouchers | First. A prepaid code adds time, can be sold anywhere, and connects no payment to an account. |
| Website: card, cryptocurrency | Adds time to an account number. |
| App Store, Google Play | Their rules usually demand their own billing for digital services sold in the app. Verify the current rules for every country before a release. Validate receipts on the server only. |

The APK from GitHub and the desktop apps need no store billing. Prefer prepaid time to
subscriptions: no stored payment method, and an account simply expires.

## Privacy and security rules

- Log no traffic, DNS queries, source addresses or connection times. Count bytes per server, not per account.
- Do not collect telemetry in the app. Publish what the service stores and for how long.
- Run VPN servers without disks for logs, with keys per server, and assume that any one can be seized:
  it may only know the UUIDs of devices, not the accounts.
- An expired account must end the tunnel visibly. The kill switch blocks until the user disconnects;
  it never falls back silently.
- Later, blind signatures (Privacy Pass, RFC 9576 to 9578) can prove *a paid device* to the servers
  without telling even us which one. The separation above keeps this possible.

## Order of work

1. Account API with vouchers, device keys and the signed list; agent on two servers.
2. *Add account* in the app next to *Add a connection*; server groups by country are already there.
3. Website payments, then store billing, after a legal check: consumer law, taxes, and the rules
   for VPN providers in the countries of operation.
4. An independent audit before advertising anonymity.
