// 消息内嵌图片渲染：blob 以内容寻址存储，URL 为 /api/blobs/<sha256>
// （cookie 鉴权、同源，<img> 可直接加载；服务端已做 mediaType 白名单 + nosniff）。
// 缩略图 flex-wrap + 懒加载，点击新窗口看原图。

import type { ImageRef } from "../../types";

export function ImagesView({ imgs }: { imgs: ImageRef[] }) {
  if (imgs.length === 0) return null;
  return (
    <div className="mt-2 flex flex-wrap gap-2">
      {imgs.map((img, i) => (
        <a
          key={`${img.sha256}-${i}`}
          href={`/api/blobs/${img.sha256}`}
          target="_blank"
          rel="noopener"
        >
          <img
            loading="lazy"
            alt={`图片 ${i + 1}`}
            className="max-h-64 rounded-md border border-zinc-800"
            src={`/api/blobs/${img.sha256}`}
          />
        </a>
      ))}
    </div>
  );
}
