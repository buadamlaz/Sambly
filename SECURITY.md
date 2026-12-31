# Security policy

Please report a vulnerability privately, not in a public issue: on GitHub,
open the **Security** tab of this repository and choose **Report a
vulnerability**.

Say which version (`sambly --version`), what you did and what happened.
Only the newest version gets fixes.

Sambly runs as root and its administrator can, by design, change `smb.conf`,
Samba accounts and every file in the allowed folders (all files, if the
operator allowed `/`). Something an
administrator can already do in the UI is not a vulnerability; reaching it
without signing in, or reaching files outside the allowed folders, is.
