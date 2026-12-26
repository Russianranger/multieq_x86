#!/bin/bash
# Runs TestUnderGamescope in an Arch Linux container (see workflows/gamemode.yml).
set -euo pipefail
pacman -Syu --noconfirm --needed gamescope vulkan-swrast xorg-xwayland xorg-xprop xdotool xterm go gcc gtk3 nss alsa-lib libcups \
  imagemagick ttf-dejavu noto-fonts > /tmp/pacman.log 2>&1 || { tail -40 /tmp/pacman.log; exit 1; }
pacman -Q gamescope mesa xorg-xwayland

# There is no graphics card here. gamescope draws with lavapipe, which shares
# its pictures through /dev/udmabuf, and that is missing, too. This stands in
# for it: the pictures are plain memory, which does for programs that all draw
# with the processor.
cat > /tmp/udmabuf.c <<'END'
#define _GNU_SOURCE
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <linux/dma-buf.h>
#include <linux/udmabuf.h>
#include <pthread.h>
#include <stdarg.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/mman.h>
#include <sys/timerfd.h>
#include <unistd.h>
static int stand_in(const char *path) { return strcmp(path, "/dev/udmabuf") == 0 ? memfd_create("udmabuf", MFD_CLOEXEC) : -1; }
#define OPEN(name) int name(const char *path, int flags, ...) { \
	static int (*real)(const char *, int, ...); \
	int fd = stand_in(path); \
	va_list a; va_start(a, flags); mode_t mode = va_arg(a, mode_t); va_end(a); \
	if (!real) real = dlsym(RTLD_NEXT, #name); \
	return fd >= 0 ? fd : real(path, flags, mode); }
OPEN(open)
OPEN(open64)
int ioctl(int fd, unsigned long what, ...) {
	static int (*real)(int, unsigned long, ...);
	va_list a; va_start(a, what); void *arg = va_arg(a, void *); va_end(a);
	if (what == UDMABUF_CREATE) return fcntl(((struct udmabuf_create *)arg)->memfd, F_DUPFD_CLOEXEC, 0);
	if (!real) real = dlsym(RTLD_NEXT, "ioctl");
	int r = real(fd, what, arg);
	return what == DMA_BUF_IOCTL_SYNC ? 0 : r;
}
// gamescope waits for a picture to be finished, which plain memory always is.
// It says so a moment later, as a graphics card would.
static int ready[4096];
static pthread_mutex_t lock = PTHREAD_MUTEX_INITIALIZER;
int epoll_ctl(int ep, int op, int fd, struct epoll_event *ev) {
	static int (*real)(int, int, int, struct epoll_event *);
	if (!real) real = dlsym(RTLD_NEXT, "epoll_ctl");
	pthread_mutex_lock(&lock);
	int known = fd >= 0 && fd < 4096 && ready[fd];
	int r = real(ep, op, known && op != EPOLL_CTL_ADD ? ready[fd] : fd, ev);
	if (known && op != EPOLL_CTL_MOD) { close(ready[fd]); ready[fd] = 0; }
	if (op == EPOLL_CTL_ADD && r < 0 && errno == EPERM && fd < 4096) {
		struct itimerspec moment = {.it_value.tv_nsec = 2000000};
		ready[fd] = timerfd_create(CLOCK_MONOTONIC, TFD_CLOEXEC);
		timerfd_settime(ready[fd], 0, &moment, 0);
		r = real(ep, op, ready[fd], ev);
	}
	pthread_mutex_unlock(&lock);
	return r;
}
END
gcc -shared -fPIC -O2 -o /tmp/udmabuf.so /tmp/udmabuf.c
printf '#!/bin/sh\nLD_PRELOAD=/tmp/udmabuf.so exec /usr/bin/gamescope "$@"\n' > /usr/local/bin/gamescope
chmod 755 /usr/local/bin/gamescope

useradd -m deck
install -d -m700 -o deck /run/user/1000
install -d -m1777 /tmp/.X11-unix
install -d -o deck /tmp/shots
chmod a+rw /dev/uinput
(while sleep 0.2; do chmod a+rw /dev/input/event* 2> /dev/null; done) & # what udev does for the player of a Deck
set +e
# TEMPORARY: does a plain X program show its last picture?
cat > /tmp/plain.sh <<'END'
#!/bin/bash
unset LD_PRELOAD
xterm -fs 24 -fa DejaVuSansMono -geometry 40x12 -e bash -c 'for i in 1 2 3; do echo LINE $i; sleep 0.004; echo more; sleep 0.012; echo again; sleep 0.02; echo last $i; sleep 1; done; sleep 20' &
sleep 8
id=$(xprop -root GAMESCOPE_FOCUSED_WINDOW | sed 's/.*= //')
gamescopectl screenshot /tmp/shots/plain-a.png; sleep 1
magick import -window "$id" /tmp/shots/plain-a-x.png
sleep 2; gamescopectl screenshot /tmp/shots/plain-b.png; sleep 1
xdotool mousemove 300 300; sleep 1; gamescopectl screenshot /tmp/shots/plain-c.png; sleep 1
kill %1
END
chmod 755 /tmp/plain.sh
runuser -u deck -- env HOME=/home/deck XDG_RUNTIME_DIR=/run/user/1000 LANG=C.UTF-8 VK_ICD_FILENAMES="$(ls /usr/share/vulkan/icd.d/lvp_icd*.json | head -1)" \
  gamescope --backend headless -W 1280 -H 800 -w 1280 -h 800 -- /tmp/plain.sh 2>&1 | grep -vE "scriptmgr|supported DRM|0x3" | tail -40
runuser -u deck -- env HOME=/home/deck XDG_RUNTIME_DIR=/run/user/1000 LANG=C.UTF-8 GOFLAGS=-buildvcs=false \
  VK_ICD_FILENAMES="$(ls /usr/share/vulkan/icd.d/lvp_icd*.json | head -1)" MULTIEQ_GAMESCOPE=1 MULTIEQ_SHOTS=/tmp/shots \
  go test ./cmd/multieq -run TestUnderGamescope -v -timeout 20m
result=$?
for f in /tmp/shots/*.png; do
  [ -e "$f" ] && magick "$f" -resize 800x -quality 70 "/src/shots/$(basename "$f" .png).jpg"
done
exit $result
