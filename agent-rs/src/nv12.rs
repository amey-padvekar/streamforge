//! Converts screen pixels to NV12, the form video encoders read: full-size brightness, then half-size colour.

/// A size that the encoder accepts, and how many screen pixels make one video pixel in each direction.
/// shortcut: big screens are halved, because the encoder runs on the processor. Use a hardware encoder to show them in full.
pub fn video_size(width: u32, height: u32) -> (u32, u32, usize) {
    let step = if width * height > 2560 * 1600 { 2 } else { 1 };
    ((width / step) & !1, (height / step) & !1, step as usize)
}

/// Converts BGRA rows that are `stride` bytes apart, in the BT.709 limited range.
pub fn convert(bgra: &[u8], stride: usize, width: usize, height: usize, step: usize, out: &mut Vec<u8>) {
    out.resize(width * height * 3 / 2, 0);
    let (luma, chroma) = out.split_at_mut(width * height);
    // The sums of blue, green and red for two rows of video pixels.
    let mut rows = [vec![[0u32; 3]; width], vec![[0u32; 3]; width]];
    let area = (step * step) as u32;
    for (y, (luma, chroma)) in luma.chunks_exact_mut(width * 2).zip(chroma.chunks_exact_mut(width)).enumerate() {
        for (i, (row, luma)) in rows.iter_mut().zip(luma.chunks_exact_mut(width)).enumerate() {
            let top = (y * 2 + i) * step;
            if step == 1 {
                for (sum, pixel) in row.iter_mut().zip(bgra[top * stride..][..width * 4].as_chunks::<4>().0) {
                    *sum = [pixel[0].into(), pixel[1].into(), pixel[2].into()];
                }
            } else {
                row.fill([0; 3]);
                for line in 0..step {
                    let pixels = &bgra[(top + line) * stride..][..width * step * 4];
                    for (sum, block) in row.iter_mut().zip(pixels.chunks_exact(step * 4)) {
                        for pixel in block.as_chunks::<4>().0 {
                            for c in 0..3 {
                                sum[c] += u32::from(pixel[c]);
                            }
                        }
                    }
                }
                for sum in row.iter_mut() {
                    *sum = sum.map(|c| c / area);
                }
            }
            for (out, [b, g, r]) in luma.iter_mut().zip(row.iter()) {
                *out = ((47 * r + 157 * g + 16 * b + 128) / 256 + 16) as u8;
            }
        }
        let (upper, lower) = (rows[0].as_chunks::<2>().0, rows[1].as_chunks::<2>().0);
        for (out, (upper, lower)) in chroma.as_chunks_mut::<2>().0.iter_mut().zip(upper.iter().zip(lower)) {
            let [b, g, r] = [0, 1, 2].map(|c| ((upper[0][c] + upper[1][c] + lower[0][c] + lower[1][c]) / 4) as i32);
            out[0] = ((-26 * r - 86 * g + 112 * b + 128 + (128 << 8)) / 256) as u8;
            out[1] = ((112 * r - 102 * g - 10 * b + 128 + (128 << 8)) / 256) as u8;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn filled(bgr: [u8; 3], width: usize, height: usize, step: usize) -> Vec<u8> {
        let stride = width * step * 4 + 12; // Rows from a graphics card are often padded.
        let mut bgra = vec![77; stride * height * step];
        for row in bgra.chunks_exact_mut(stride) {
            for pixel in row[..width * step * 4].as_chunks_mut::<4>().0 {
                pixel[..3].copy_from_slice(&bgr);
            }
        }
        let mut out = vec![1; 3]; // Reused from a picture of another size.
        convert(&bgra, stride, width, height, step, &mut out);
        out
    }

    #[test]
    fn converts_known_colours() {
        // From the BT.709 definition, limited range.
        for (name, bgr, yuv) in [
            ("black", [0, 0, 0], [16, 128, 128]),
            ("white", [255, 255, 255], [235, 128, 128]),
            ("red", [0, 0, 255], [63, 102, 240]),
            ("green", [0, 255, 0], [173, 42, 26]),
            ("blue", [255, 0, 0], [32, 240, 118]),
        ] {
            for step in [1, 2] {
                let out = filled(bgr, 4, 2, step);
                assert_eq!(out.len(), 12);
                let near = |part: &[u8], want: u8| part.iter().all(|&v| v.abs_diff(want) <= 1);
                let (u, v): (Vec<u8>, Vec<u8>) = out[8..].as_chunks::<2>().0.iter().map(|&[u, v]| (u, v)).unzip();
                assert!(
                    near(&out[..8], yuv[0]) && near(&u, yuv[1]) && near(&v, yuv[2]),
                    "{name}, step {step}: {out:?}"
                );
            }
        }
    }

    #[test]
    fn keeps_every_pixel_in_its_place() {
        // One white pixel at x 2, y 1 of a black 4x2 picture.
        let mut bgra = vec![0; 32];
        bgra[16 + 8..16 + 12].fill(255);
        let mut out = Vec::new();
        convert(&bgra, 16, 4, 2, 1, &mut out);
        assert_eq!(out[..8], [16, 16, 16, 16, 16, 16, 235, 16]);
    }

    #[test]
    fn halves_only_big_screens() {
        assert_eq!(video_size(1920, 1080), (1920, 1080, 1));
        assert_eq!(video_size(2560, 1440), (2560, 1440, 1));
        assert_eq!(video_size(3840, 2160), (1920, 1080, 2));
        assert_eq!(video_size(1367, 769), (1366, 768, 1));
    }

    #[test]
    #[ignore = "measures speed: cargo test --release speed -- --ignored --nocapture"]
    fn speed() {
        let (width, height) = (1920, 1080);
        let bgra = vec![99; width * height * 4];
        let mut out = Vec::new();
        let started = std::time::Instant::now();
        (0..100).for_each(|_| convert(&bgra, width * 4, width, height, 1, &mut out));
        println!("{:?} for each picture", started.elapsed() / 100);
    }
}
