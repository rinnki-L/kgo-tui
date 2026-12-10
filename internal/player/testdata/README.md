# 测试音频样本

本地用 ffmpeg 生成，仅用于 `internal/player` 的解码/定位测试，体积均 < 100KB：

```bash
# sample.wav：2 秒、单声道、22050Hz、16-bit PCM（88,278 字节）
ffmpeg -f lavfi -i "sine=frequency=440:duration=2:sample_rate=22050" \
  -ac 1 -ar 22050 -c:a pcm_s16le sample.wav

# sample.ogg：2 秒、双声道、44100Hz、libvorbis（9,598 字节）
ffmpeg -f lavfi -i "sine=frequency=440:duration=2:sample_rate=44100" \
  -ac 2 -ar 44100 -c:a libvorbis -q:a 4 sample.ogg
```

`sample.mp3` / `sample.flac` 为此前已有的样本，保持不变。
