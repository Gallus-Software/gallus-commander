# Accessing a Linux server with root rights

Gallus-Commander connects over SFTP. How you get root rights depends on whether the server lets you log in as `root` directly.

## Case 1: logging in as root is allowed

This is the easy case. Press `F2` and create a connection:

| Field | Value |
|-------|-------|
| Protocol | SFTP |
| Host (name or IP) | address of the server |
| Port | usually 22 |
| User | `root` |
| Login | password or SSH key |

Nothing else is needed. Many servers forbid root logins for security (`PermitRootLogin no` or `DenyUsers root` in `/etc/ssh/sshd_config`). Then case 2 applies.

## Case 2: only a normal user may log in, root rights come from sudo

Gallus-Commander logs in as a normal user and starts the SFTP service on the server with `sudo`. The panel then shows the whole file system with root rights. Gallus-Commander cannot ask for a sudo password, so the server needs a rule that allows exactly this one command without a password.

### Step 1: find the path of the SFTP service

On the server:

```
grep -i sftp /etc/ssh/sshd_config
```

The line `Subsystem sftp ...` names the path. Usual places:

| Distribution | Path |
|--------------|------|
| Debian, Ubuntu, Raspberry Pi OS | `/usr/lib/openssh/sftp-server` |
| RHEL, Rocky, Alma, Fedora, openSUSE | `/usr/libexec/openssh/sftp-server` |
| Arch | `/usr/lib/ssh/sftp-server` |

If it says `internal-sftp`, there is no separate file. Look for one with `find / -name sftp-server 2>/dev/null`.

### Step 2: create the sudoers rule

As a user who may use sudo, here `rwa` (replace user and path with yours):

```
echo 'rwa ALL=(root) NOPASSWD: /usr/lib/openssh/sftp-server' | sudo tee /etc/sudoers.d/gcom-sftp
sudo chmod 440 /etc/sudoers.d/gcom-sftp
sudo visudo -c
```

`visudo -c` must report "parsed OK" for the new file. A broken sudoers file can lock sudo, so always check.

Check that no password is asked any more:

```
sudo -n /usr/lib/openssh/sftp-server -h
```

The help text appears. If sudo says "a password is required", the rule does not match (wrong user or path).

### Step 3: set up SSH key login (recommended)

On the computer where Gallus-Commander runs:

```
ssh-keygen -t ed25519 -f ~/.ssh/gcom_server -N ''
ssh-copy-id -i ~/.ssh/gcom_server.pub -p 22 rwa@server
```

The user's password works too, but a key is safer and more comfortable.

### Step 4: enter the connection in Gallus-Commander

`F2`, then `Insert` (new connection):

| Field | Value |
|-------|-------|
| Protocol | SFTP |
| Host (name or IP) | address of the server |
| Port | port of sshd |
| User | `rwa` (the normal user, not root) |
| Login | SSH key |
| Key file | `/home/me/.ssh/gcom_server` (path on the computer where Gallus-Commander runs) |
| SFTP command | `sudo -n /usr/lib/openssh/sftp-server` |

The SFTP command field is the key. If it stays empty you only work with the rights of the user.

### When something fails

| Message | Cause |
|---------|-------|
| `unable to authenticate` | wrong user name (typo, extra character), key not installed, or wrong password |
| `sudo: a password is required` | the sudoers rule is missing or does not match user and path |
| `no such file or directory` for the command | the path of `sftp-server` is wrong (step 1) |
| `sudo: sorry, you must have a tty` | older systems with `Defaults requiretty`: add `Defaults:rwa !requiretty` with `visudo` |
| `permission denied` in the panel | the SFTP command is empty, or the connection was opened before the change: disconnect and connect again |

When the command fails, Gallus-Commander shows the error message of the server.

## What does not work: `su -`

`su -` starts an interactive root session and asks for the root password at a terminal. Gallus-Commander cannot do that, because SFTP has no way to type a password in the middle of a session. If you only have `su`, set up sudo instead (step 2); it is the usual way anyway.

## Security note

The rule gives the user read and write access to every file on the server through the SFTP service, which in effect is root. Protect the user's key like a root key:

- Keep the private key only on computers you trust.
- A passphrase on the key helps if the computer is lost.
- Allow only this one command in the sudoers rule, never `ALL`.
