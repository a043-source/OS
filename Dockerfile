# OldPC2Cloud ISO builder image (Debian 13 trixie, amd64).
#
# Build the image:
#   docker build -t oldpc2cloud-builder .
#
# Build the ISO from the repository root (Docker Desktop, Linux containers):
#   docker run --rm --privileged -v "${PWD}:/src" oldpc2cloud-builder
#
# The project is copied to /work inside the container and built there; the ISO
# and its checksum are copied back to dist/. live-build needs root, mount and
# chroot inside the container, so --privileged is required. Test the ISO in a
# virtual machine on Windows (see README.md).
#
# Linux hosts can instead run: sudo ./build-iso.sh --install-deps
FROM debian:trixie

ENV DEBIAN_FRONTEND=noninteractive

# The same host packages as HOST_APT_PACKAGES in build-iso.sh (Linux amd64).
RUN apt-get update \
	&& apt-get install -y --no-install-recommends \
		live-build \
		debootstrap \
		xorriso \
		squashfs-tools \
		mtools \
		dosfstools \
		syslinux-common \
		isolinux \
		syslinux-utils \
		grub-common \
		grub-pc-bin \
		grub-efi-amd64-bin \
		debian-archive-keyring \
		ca-certificates \
		file \
		wget \
		xz-utils \
		cpio \
		gzip \
		bzip2 \
		golang-go \
	&& rm -rf /var/lib/apt/lists/*

WORKDIR /src

ENTRYPOINT ["/src/build-iso.sh", "--in-container"]
