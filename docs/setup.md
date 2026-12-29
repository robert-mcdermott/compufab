# From nothing to the first notebook

This is for whoever sets up a pool and takes care of it. To try CompuFab on one machine first, see the [quick
start](quick-start.md).

## Step by step

1. **Choose the server.** Any Linux machine that is always on will do. It needs little, but its disk holds what jobs leave
   behind.
2. **Give it a name** that everyone can look up, such as `fab.example.org`. People and machines keep using the address they
   started with, so changing it later is work.
3. **Get a certificate for that name** that browsers trust. Without one CompuFab works too, but everyone's browser warns them.
4. **Let these through** any firewall. The machines of the pool open no ports at all.

   | From | To the server's ports |
   |---|---|
   | People's browsers | 8443, or the one you choose, and 8500 to 8599 for apps |
   | Machines of the pool | 8443, or the one you choose |

5. **[Install the server](install.md#the-server),** and log in as its first administrator.
6. **Open the portal** with the link that this prints, and choose a password for yourself:

   ```bash
   cfab portal
   ```

7. **[Add a machine](install.md#each-machine-of-the-pool).** It shows up on the dashboard as soon as its agent runs.
8. **Try it as your users will.** Under **Apps**, launch JupyterLab and open it. The first time, the machine downloads about
   400 MB.
9. **Add the first person,** as below.

## Afterwards

Most things can be done in the portal or on the command line, whichever you like better. Commands that begin with `sudo cfab`
run on the machine they are about. All others run anywhere, once you have logged in with `cfab login`.

- [Machines](machines.md): what their owners offer, GPUs, repairs, and taking one out
- [People and projects](people.md): invitations, lost passwords, and limits
- [Apps in the catalog](catalog.md): adding your own
- [Private images](private-images.md): logins for images that are not public
- [Monitoring](monitoring.md): what to look at now and then
- [Updates and backups](backup.md): do both, and try out a backup once
