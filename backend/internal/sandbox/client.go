package sandbox

import (
	"context"
	"fmt"
	"time"

	"tsunagu/backend/internal/contenttype"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
)

// must exceed the sandbox's own 100s OkHttp call timeout
const defaultCallTimeout = 110 * time.Second

const maxImageBytes = 64 << 20

func ContentTypeToProto(s string) sandboxv1.ContentType {
	switch s {
	case contenttype.Manga:
		return sandboxv1.ContentType_MANGA
	case contenttype.Novel:
		return sandboxv1.ContentType_NOVEL
	case contenttype.Anime:
		return sandboxv1.ContentType_ANIME
	default:
		return sandboxv1.ContentType_CONTENT_TYPE_UNSPECIFIED
	}
}

type Client struct {
	conn        *grpc.ClientConn
	rpc         sandboxv1.ExtensionServiceClient
	callTimeout time.Duration
}

func NewClient(addr, token string) (*Client, error) {
	opts := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{
			Time:                20 * time.Second,
			Timeout:             5 * time.Second,
			PermitWithoutStream: true,
		}),
		grpc.WithDefaultServiceConfig(`{"loadBalancingConfig": [{"round_robin":{}}]}`),
		// Long-strip pages routinely exceed gRPC's 4MB default.
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxImageBytes)),
	}
	if token != "" {
		opts = append(opts, grpc.WithPerRPCCredentials(bearerToken(token)))
	}
	conn, err := grpc.NewClient(addr, opts...)
	if err != nil {
		return nil, fmt.Errorf("dial sandbox at %s: %w", addr, err)
	}
	return &Client{
		conn:        conn,
		rpc:         sandboxv1.NewExtensionServiceClient(conn),
		callTimeout: defaultCallTimeout,
	}, nil
}

func (c *Client) Close() error {
	return c.conn.Close()
}

// usable reports whether the connection can still reach the sandbox.
func (c *Client) usable() bool {
	s := c.conn.GetState()
	return s != connectivity.Shutdown && s != connectivity.TransientFailure
}

func (c *Client) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, c.callTimeout)
}

func (c *Client) LoadExtensions(ctx context.Context, exts []*sandboxv1.ExtensionToLoad) (*sandboxv1.ExtensionList, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.LoadExtensions(ctx, &sandboxv1.LoadExtensionsRequest{Extensions: exts})
}

func (c *Client) ListLoadedExtensions(ctx context.Context) (*sandboxv1.ExtensionList, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.ListLoadedExtensions(ctx, &sandboxv1.Empty{})
}

func (c *Client) UnloadExtension(ctx context.Context, extensionID string) (*sandboxv1.Empty, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.UnloadExtension(ctx, &sandboxv1.ExtensionRequest{ExtensionId: extensionID})
}

func (c *Client) Search(ctx context.Context, extensionID, query string, page int32, filters []*sandboxv1.FilterNode) (*sandboxv1.SearchResponse, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.Search(ctx, &sandboxv1.SearchRequest{ExtensionId: extensionID, Query: query, Page: page, Filters: filters})
}

func (c *Client) GetDetails(ctx context.Context, extensionID, sourceEntryID string) (*sandboxv1.EntryDetails, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.GetDetails(ctx, &sandboxv1.EntryRequest{ExtensionId: extensionID, SourceEntryId: sourceEntryID})
}

func (c *Client) GetChapters(ctx context.Context, extensionID, sourceEntryID string) (*sandboxv1.ChapterList, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.GetChapters(ctx, &sandboxv1.EntryRequest{ExtensionId: extensionID, SourceEntryId: sourceEntryID})
}

func (c *Client) GetPages(ctx context.Context, extensionID, sourceEntryID, sourceChapterID string) (*sandboxv1.PageList, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.GetPages(ctx, &sandboxv1.ChapterRequest{
		ExtensionId:     extensionID,
		SourceEntryId:   sourceEntryID,
		SourceChapterId: sourceChapterID,
	})
}

func (c *Client) GetChapterText(ctx context.Context, extensionID, sourceEntryID, sourceChapterID string) (*sandboxv1.TextContent, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.GetChapterText(ctx, &sandboxv1.ChapterRequest{
		ExtensionId:     extensionID,
		SourceEntryId:   sourceEntryID,
		SourceChapterId: sourceChapterID,
	})
}

func (c *Client) GetEpisodes(ctx context.Context, extensionID, sourceEntryID string) (*sandboxv1.EpisodeList, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.GetEpisodes(ctx, &sandboxv1.EntryRequest{ExtensionId: extensionID, SourceEntryId: sourceEntryID})
}

func (c *Client) GetSeasons(ctx context.Context, extensionID, sourceEntryID string) (*sandboxv1.SeasonList, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.GetSeasons(ctx, &sandboxv1.EntryRequest{ExtensionId: extensionID, SourceEntryId: sourceEntryID})
}

func (c *Client) GetVideoStream(ctx context.Context, extensionID, sourceEntryID, sourceEpisodeID string) (*sandboxv1.StreamInfo, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.GetVideoStream(ctx, &sandboxv1.EpisodeRequest{
		ExtensionId:     extensionID,
		SourceEntryId:   sourceEntryID,
		SourceEpisodeId: sourceEpisodeID,
	})
}

func (c *Client) GetPopularManga(ctx context.Context, extensionID string, page int32) (*sandboxv1.SearchResponse, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.GetPopularManga(ctx, &sandboxv1.BrowseRequest{ExtensionId: extensionID, Page: page})
}

func (c *Client) GetLatestUpdates(ctx context.Context, extensionID string, page int32) (*sandboxv1.SearchResponse, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.GetLatestUpdates(ctx, &sandboxv1.BrowseRequest{ExtensionId: extensionID, Page: page})
}

func (c *Client) GetFilterList(ctx context.Context, extensionID string) (*sandboxv1.GetFilterListResponse, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.GetFilterList(ctx, &sandboxv1.GetFilterListRequest{ExtensionId: extensionID})
}

func (c *Client) GetSourcePreferences(ctx context.Context, extensionID string) (*sandboxv1.GetSourcePreferencesResponse, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.GetSourcePreferences(ctx, &sandboxv1.GetSourcePreferencesRequest{ExtensionId: extensionID})
}

func (c *Client) SetSourcePreference(ctx context.Context, extensionID, key, value string) error {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	_, err := c.rpc.SetSourcePreference(ctx, &sandboxv1.SetSourcePreferenceRequest{
		ExtensionId: extensionID, Key: key, Value: value,
	})
	return err
}

// BrowserCookies reads, or with apply stores, the cookies and User-Agent sources use for url's host.
func (c *Client) BrowserCookies(ctx context.Context, url, stateJSON string, apply bool) (string, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	resp, err := c.rpc.BrowserCookies(ctx, &sandboxv1.BrowserCookiesRequest{Url: url, StateJson: stateJSON, Apply: apply})
	if err != nil {
		return "", err
	}
	return resp.GetStateJson(), nil
}

func (c *Client) PeekExtension(ctx context.Context, filePath string) (*sandboxv1.ExtensionMetadata, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.PeekExtension(ctx, &sandboxv1.PeekExtensionRequest{FilePath: filePath})
}

func (c *Client) GetImageBytes(ctx context.Context, extensionID, imageURL string) (*sandboxv1.ImageData, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	return c.rpc.GetImageBytes(ctx, &sandboxv1.ImageRequest{
		ExtensionId: extensionID,
		ImageUrl:    imageURL,
	})
}

type bearerToken string

func (t bearerToken) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(t)}, nil
}

func (bearerToken) RequireTransportSecurity() bool { return false }
