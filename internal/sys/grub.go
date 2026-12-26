package sys

// GrubDropIn is where the kernel guard pins the boot kernel on Debian's
// GRUB: GRUB_DEFAULT set to the kernel's menu entry, read by update-grub
// after /etc/default/grub (whose own setting it overrides while it's
// there). Without a pin it holds only a comment.
const GrubDropIn = "/etc/default/grub.d/packrat-kernel.cfg"
