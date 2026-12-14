package rest

import (
	"context"
	"time"

	"tsunagu/backend/internal/sandbox"

	"golang.org/x/sync/singleflight"
)

var (
	mangaImages     = newSegCache(DefaultMangaImageCacheBytes, mangaImageIdle)
	mangaImageGroup singleflight.Group
	// Half the extension host's 8 image slots, so a page being read finds one free.
	prefetchSem = make(chan struct{}, 4)
)

func mangaImageKey(extensionID, url string) string {
	return extensionID + "\x00" + url
}

// mangaFetchTimeout bounds one shared page fetch.
const mangaFetchTimeout = 60 * time.Second

func fetchMangaImage(ctx context.Context, client *sandbox.Client, extensionID, url string) ([]byte, string, error) {
	return sharedImageFetch(ctx, mangaImageKey(extensionID, url), func(ctx context.Context) ([]byte, string, error) {
		img, err := client.GetImageBytes(ctx, extensionID, url)
		if err != nil {
			return nil, "", err
		}
		return img.GetData(), img.GetContentType(), nil
	})
}

// sharedImageFetch uses its own context so one caller cancelling doesn't fail the rest.
func sharedImageFetch(ctx context.Context, key string, fetch func(context.Context) ([]byte, string, error)) ([]byte, string, error) {
	if data, ct, ok := mangaImages.get(key); ok {
		return data, ct, nil
	}
	ch := mangaImageGroup.DoChan(key, func() (any, error) {
		if data, ct, ok := mangaImages.get(key); ok {
			return [2]any{data, ct}, nil
		}
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mangaFetchTimeout)
		defer cancel()
		data, ct, err := fetch(fctx)
		if err != nil {
			return nil, err
		}
		if len(data) > 0 {
			mangaImages.put(key, data, ct)
		}
		return [2]any{data, ct}, nil
	})
	select {
	case <-ctx.Done():
		return nil, "", ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, "", res.Err
		}
		pair := res.Val.([2]any)
		data, _ := pair[0].([]byte)
		ct, _ := pair[1].(string)
		return data, ct, nil
	}
}

// prefetchMangaImages warms the image cache in the background, in order.
func prefetchMangaImages(client *sandbox.Client, extensionID string, urls []string) {
	var todo []string
	for _, u := range urls {
		if u == "" {
			continue
		}
		if _, _, ok := mangaImages.get(mangaImageKey(extensionID, u)); !ok {
			todo = append(todo, u)
		}
	}
	if len(todo) == 0 {
		return
	}
	go func() {
		deadline := time.NewTimer(prefetchQueueWait)
		defer deadline.Stop()
		for _, u := range todo {
			select {
			case prefetchSem <- struct{}{}:
			case <-deadline.C:
				return
			}
			go func() {
				defer func() { <-prefetchSem }()
				ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				defer cancel()
				_, _, _ = fetchMangaImage(ctx, client, extensionID, u)
			}()
		}
	}()
}

const prefetchQueueWait = time.Minute
