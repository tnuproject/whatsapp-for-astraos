#!/bin/bash
# ffmpeg.sh ARCH OUT: ffmpeg for phones with astraOS (aarch64 or x86_64), as one program that needs nothing but Android.
# A phone has none of its own, and voice messages, films and stickers have to be made ready for the service. It is built from
# the unchanged sources of its makers, without any part that reaches the network. NDK says where the NDK of Android is.
set -euo pipefail; arch=$1; mkdir -p "$2"; out=$(cd "$2" && pwd); w=$(mktemp -d); cd "$w"; api=29
B="$NDK/toolchains/llvm/prebuilt/linux-x86_64/bin"; export PATH="$B:$PATH"; T=$arch-linux-android; P="$w/all"; j=$(nproc)
export CC=$T$api-clang CXX=$T$api-clang++ AR=llvm-ar RANLIB=llvm-ranlib STRIP=llvm-strip PKG_CONFIG_PATH="$P/lib/pkgconfig" PKG_CONFIG_LIBDIR="$P/lib/pkgconfig"
at() { git init -q "$1"; git -C "$1" fetch -q --depth 1 "$2" "$3"; git -C "$1" checkout -q FETCH_HEAD; echo "$2 $3 $(git -C "$1" rev-parse HEAD)" >> "$out/FFMPEG-SOURCES.txt"; }
: > "$out/FFMPEG-SOURCES.txt"
at x264 https://code.videolan.org/videolan/x264.git b35605ace3ddf7c1a5d67a2eb553f034aef41d55 &
at opus https://github.com/xiph/opus.git refs/tags/v1.6.1 & at webp https://github.com/webmproject/libwebp.git refs/tags/v1.6.0 &
at ffmpeg https://github.com/FFmpeg/FFmpeg.git refs/tags/n8.1.4 & wait
cm() { cmake -S "$1" -B "b-$1" -G Ninja -DCMAKE_BUILD_TYPE=Release -DCMAKE_TOOLCHAIN_FILE="$NDK/build/cmake/android.toolchain.cmake" -DANDROID_ABI=$([ $arch = aarch64 ] && echo arm64-v8a || echo x86_64) -DANDROID_PLATFORM=android-$api -DCMAKE_INSTALL_PREFIX="$P" -DBUILD_SHARED_LIBS=OFF "${@:2}" > /dev/null; cmake --build "b-$1" --target install -j "$j" > /dev/null; }
cm opus -DOPUS_BUILD_PROGRAMS=OFF -DOPUS_BUILD_TESTING=OFF
cm webp -DWEBP_BUILD_ANIM_UTILS=OFF -DWEBP_BUILD_CWEBP=OFF -DWEBP_BUILD_DWEBP=OFF -DWEBP_BUILD_GIF2WEBP=OFF -DWEBP_BUILD_IMG2WEBP=OFF -DWEBP_BUILD_VWEBP=OFF -DWEBP_BUILD_WEBPINFO=OFF -DWEBP_BUILD_WEBPMUX=OFF -DWEBP_BUILD_EXTRAS=OFF
(cd x264; [ $arch = x86_64 ] || export AS="$CC"; [ $arch = x86_64 ] && export AS=nasm; ./configure --host=$T --cross-prefix=llvm- --prefix="$P" --enable-static --enable-pic --disable-cli --disable-opencl --bit-depth=8 > /dev/null; make -j "$j" install > /dev/null 2>&1)
cd ffmpeg
./configure --target-os=android --arch=$arch --enable-cross-compile --cc="$CC" --cxx="$CXX" --ld="$CC" --ar=llvm-ar --nm=llvm-nm --ranlib=llvm-ranlib --strip=llvm-strip --pkg-config=pkg-config --pkg-config-flags=--static \
  --extra-cflags="-I$P/include -ffunction-sections -fdata-sections" --extra-ldflags="-L$P/lib -Wl,--gc-sections -Wl,-z,max-page-size=16384" --extra-libs="-lm" \
  --enable-gpl --enable-libx264 --enable-libopus --enable-libwebp --enable-small --enable-pic --disable-shared --enable-static --disable-doc --disable-ffplay --disable-ffprobe --disable-network --disable-devices --disable-debug --disable-vulkan --disable-mediacodec --disable-jni \
  --disable-encoders --enable-encoder=libx264,libopus,libwebp,libwebp_anim,aac,png,mjpeg,gif,pcm_s16le,rawvideo,wrapped_avframe --disable-muxers --enable-muxer=mp4,mov,ogg,opus,webp,image2,image2pipe,mjpeg,gif,wav,pcm_s16le,rawvideo,null,ipod,mp3 \
  --disable-protocols --enable-protocol=file,pipe --disable-filters --enable-filter=scale,format,pad,crop,transpose,hflip,vflip,rotate,fps,setpts,asetpts,trim,atrim,aresample,aformat,anull,null,volume,overlay,palettegen,paletteuse,split,alphamerge,geq,loudnorm,showwavespic > conf.txt || { tail -5 conf.txt ffbuild/config.log; exit 1; }
make -j "$j" ffmpeg > make.txt 2>&1 || { /usr/bin/grep -n "error" make.txt | head; tail -5 make.txt; exit 1; }
llvm-strip ffmpeg -o "$out/ffmpeg"
{ echo "ffmpeg, x264, Opus and libwebp are in the program ffmpeg of this app, built from these sources without a change by engine/ffmpeg.sh:"; cat "$out/FFMPEG-SOURCES.txt"; echo "As it is put together here it is under the GNU GPL, version 2 or later."
  for f in LICENSE.md COPYING.GPLv2 ../x264/COPYING ../opus/COPYING ../webp/COPYING; do printf '\n======== %s ========\n\n' "$(basename "$(cd "$(dirname "$f")" && pwd)")/$(basename "$f")"; cat "$f"; done; } > "$out/FFMPEG-LICENCES.txt"
llvm-readelf -ld "$out/ffmpeg" | /usr/bin/grep -E "NEEDED|LOAD" | head; ls -l "$out/ffmpeg"; cd /; rm -rf "$w"
