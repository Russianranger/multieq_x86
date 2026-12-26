#!/bin/bash
# Runs TestUnderGamescope in an Arch Linux container (see workflows/gamemode.yml).
set -euo pipefail
pacman -Syu --noconfirm --needed gamescope vulkan-swrast xorg-xwayland xorg-xprop xdotool xterm go gtk3 nss alsa-lib libcups \
  imagemagick ttf-dejavu noto-fonts > /tmp/pacman.log 2>&1 || { tail -40 /tmp/pacman.log; exit 1; }
pacman -Q gamescope mesa xorg-xwayland
useradd -m deck
install -d -m700 -o deck /run/user/1000
install -d -m1777 /tmp/.X11-unix
install -d -o deck /tmp/shots
chmod a+rw /dev/uinput /dev/udmabuf
(while sleep 0.2; do chmod a+rw /dev/input/event* 2> /dev/null; done) & # what udev does for the player of a Deck
set +e
runuser -u deck -- env HOME=/home/deck XDG_RUNTIME_DIR=/run/user/1000 LANG=C.UTF-8 GOFLAGS=-buildvcs=false \
  VK_ICD_FILENAMES="$(ls /usr/share/vulkan/icd.d/lvp_icd*.json | head -1)" MULTIEQ_GAMESCOPE=1 MULTIEQ_SHOTS=/tmp/shots \
  go test ./cmd/multieq -run TestUnderGamescope -v -timeout 20m
result=$?
for f in /tmp/shots/*.png; do
  [ -e "$f" ] && magick "$f" -resize 800x -quality 70 "/src/shots/$(basename "$f" .png).jpg"
done
exit $result
