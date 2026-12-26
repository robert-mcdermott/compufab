# Signing in with Entra ID or another provider

This is optional. CompuFab has its own accounts, which need nothing else. If your organization already has a sign-in service,
such as Microsoft Entra ID or Keycloak, people can use that too. The sign-in page then has one more button. Passwords and
sign-in links go on working beside it, so you can still get in when the service is down.

The service has to support OpenID Connect. This has been tested with Keycloak 26.8, but **not yet with real Entra ID**: that
part follows Microsoft's documentation and the settings that Entra ID publishes. If something differs, please report it.

- [Register CompuFab](#register-compufab)
- [Tell the server](#tell-the-server)
- [How people start using it](#how-people-start-using-it)
- [Let everyone in without an invitation](#let-everyone-in-without-an-invitation)
- [When someone leaves](#when-someone-leaves)
- [When something goes wrong](#when-something-goes-wrong)

## Register CompuFab

Whoever manages the sign-in service has to do this once. They need the address to which people come back afterwards. It is
the address of your portal with `/sign-in/callback` behind it, for example:

```text
https://fab.example.org:8443/sign-in/callback
```

It has to be exactly the name and port that people use. Leave out the port if it is 443.

You get three things in return: an **issuer** address, a **client ID** and a **client secret**.

### In Microsoft Entra ID

In the [Microsoft Entra admin center](https://entra.microsoft.com), with the role Application Developer or higher:

1. Under **Entra ID**, **App registrations**, choose **New registration**. Name it, for example, CompuFab, and choose
   **Single tenant only**.
2. On its **Overview** page, copy the **Application (client) ID** and the **Directory (tenant) ID**.
3. Under **Authentication**, choose **Add Redirect URI**, then **Web**, and enter the address from above.
4. Under **Certificates & secrets**, choose **New client secret**. Copy its **Value**, not its ID. It is shown only once.

The issuer is this address, with your tenant ID in it. A domain name in its place, or `common`, does not work:

```text
https://login.microsoftonline.com/TENANT-ID/v2.0
```

CompuFab needs no permissions in Entra ID beyond signing people in. **The secret expires,** after 24 months at most. Note the
date, and see [below](#tell-the-server) for how to replace it.

### In Keycloak

Add a client of the type OpenID Connect with **Client authentication** on and the **Standard flow**, and enter the address
from above under **Valid redirect URIs**. The secret is on its tab **Credentials**. The issuer looks like
`https://login.example.org/realms/REALM`.

### In others

Ask for a confidential web client with the authorization code flow, and ID tokens signed with RS256 or ES256. PKCE can be
required; CompuFab always uses it.

## Tell the server

Put the secret in a file that only the server can read. On the server:

```bash
sudo install -m 640 -g cfab /dev/null /etc/cfab/oidc-secret
```

```bash
sudoedit /etc/cfab/oidc-secret
```

Then add three options to those in `/etc/cfab/server.conf`, all on one line:

```text
OPTIONS=--oidc-issuer https://login.microsoftonline.com/TENANT-ID/v2.0 --oidc-client CLIENT-ID --oidc-secret /etc/cfab/oidc-secret
```

```bash
sudo systemctl restart cfab-server
```

The server says at once whether it can use the service:

```bash
sudo journalctl -u cfab-server -n 20
```

Look for "people can also sign in through a provider". If the settings are wrong, it says what is.

- The button says "Sign in with Microsoft" for Entra ID, and otherwise the name of the service's computer.
  `--oidc-name Keycloak` gives it another name.
- **To replace the secret,** edit the file. The server reads it anew each time, so it needs no restart.
- The server itself has to reach the service. If it needs a proxy for that, add a line such as
  `HTTPS_PROXY=http://proxy.example.org:3128` to `server.conf`.

## How people start using it

CompuFab does not guess who someone is from a name or an email address, because those can be given to someone else later.
People show it themselves, once:

- **New people** get a link from you, as always. After opening it, they choose **Sign in with Microsoft from now on** instead
  of a password.
- **People who already have an account** sign in as before, and choose **Connect Microsoft** on their account page. It opens
  with a click on their name.

From then on, they use the button. **People** in the portal shows who is connected, and as whom. For the command line, they
[make a token](using.md#the-command-line) on their account page, as everyone does.

## Let everyone in without an invitation

With `--oidc-new-accounts`, whoever the service lets in gets an account the first time. They become members without a
project, so they cannot run anything until you [add them to one](operating.md#projects-and-limits). If their name is taken,
theirs gets a number. Nobody ever gets into an account that exists.

Without a limit, that can be your whole organization. In Entra ID, you set one under **Enterprise apps**: choose CompuFab,
then **Properties**, and set **Assignment required?** to **Yes**. Then add the people or groups under **Users and groups**.

## When someone leaves

Blocking them in the sign-in service is not enough. CompuFab does not ask it again while someone is signed in, which can be
for seven days, and their tokens and password go on working. Lock them out here too:

```bash
cfab users disable ann
```

Signing out of CompuFab does not sign people out of the service. On a shared computer, they should do both.

## When something goes wrong

| What people see | What it means |
|---|---|
| "No account here is connected with the one you used" | They have not connected it yet, or used another account there |
| "did not let you in" | The service refused, or they cancelled. The server's log has its reason |
| "does not work at the moment" | The server's log says why. Often the secret is wrong or has expired |
| "cannot be reached" | The server gets no answer from the service |
| "took too long" | They were away for more than ten minutes, or the server restarted meanwhile. Trying again helps |
| "is already connected with another account here" | They have two accounts here. Disconnect it in the other one first |
| An error page of the service itself, about a redirect address | The registered address is not exactly the one that people use |

If the server says that the token "expired" or "counts only from" a later time, its clock is wrong.
