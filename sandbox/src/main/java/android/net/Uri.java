package android.net;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** A hierarchical URI, parsed leniently like Android's: it never throws on malformed input. */
public class Uri implements Comparable<Uri> {
    // RFC 3986 appendix B.
    private static final Pattern PARTS = Pattern.compile("^(?:([^:/?#]+):)?(?://([^/?#]*))?([^?#]*)(?:\\?([^#]*))?(?:#(.*))?");
    private static final String UNRESERVED = "_-!.~'()*";

    private final String uriString;
    private final String scheme;
    private final String authority;
    private final String path;
    private final String query;
    private final String fragment;

    private Uri(String uriString) {
        this.uriString = uriString;
        Matcher m = PARTS.matcher(uriString);
        m.find();
        scheme = m.group(1);
        authority = m.group(2);
        path = m.group(3);
        query = m.group(4);
        fragment = m.group(5);
    }

    public static Uri parse(String uriString) {
        if (uriString == null) throw new NullPointerException("uriString");
        return new Uri(uriString);
    }

    public static Uri fromFile(File file) {
        if (file == null) throw new NullPointerException("file");
        return new Builder().scheme("file").authority("").path(file.getAbsolutePath()).build();
    }

    public String getScheme() { return scheme; }

    public String getEncodedAuthority() { return authority; }

    public String getAuthority() { return decode(authority); }

    public String getEncodedUserInfo() {
        if (authority == null) return null;
        int at = authority.lastIndexOf('@');
        return at < 0 ? null : authority.substring(0, at);
    }

    public String getUserInfo() { return decode(getEncodedUserInfo()); }

    public String getHost() {
        if (authority == null) return null;
        String host = authority.substring(authority.lastIndexOf('@') + 1);
        int colon = host.lastIndexOf(':');
        if (colon >= 0 && host.indexOf(']', colon) < 0) host = host.substring(0, colon);
        return decode(host);
    }

    public int getPort() {
        if (authority == null) return -1;
        String hostPort = authority.substring(authority.lastIndexOf('@') + 1);
        int colon = hostPort.lastIndexOf(':');
        if (colon < 0 || hostPort.indexOf(']', colon) >= 0) return -1;
        try {
            return Integer.parseInt(decode(hostPort.substring(colon + 1)));
        } catch (NumberFormatException e) {
            return -1;
        }
    }

    public String getEncodedPath() { return path; }

    public String getPath() { return decode(path); }

    public List<String> getPathSegments() {
        List<String> segments = new ArrayList<>();
        for (String segment : path.split("/")) {
            if (!segment.isEmpty()) segments.add(decode(segment));
        }
        return Collections.unmodifiableList(segments);
    }

    public String getLastPathSegment() {
        List<String> segments = getPathSegments();
        return segments.isEmpty() ? null : segments.get(segments.size() - 1);
    }

    public String getEncodedQuery() { return query; }

    public String getQuery() { return decode(query); }

    public String getEncodedFragment() { return fragment; }

    public String getFragment() { return decode(fragment); }

    public boolean isAbsolute() { return scheme != null; }

    public boolean isRelative() { return scheme == null; }

    public boolean isHierarchical() { return authority != null || path.startsWith("/") || scheme == null; }

    public Set<String> getQueryParameterNames() {
        Set<String> names = new LinkedHashSet<>();
        for (String[] pair : queryPairs()) names.add(decodeQueryPart(pair[0]));
        return Collections.unmodifiableSet(names);
    }

    public List<String> getQueryParameters(String key) {
        if (key == null) throw new NullPointerException("key");
        List<String> values = new ArrayList<>();
        for (String[] pair : queryPairs()) {
            if (decodeQueryPart(pair[0]).equals(key)) values.add(decodeQueryPart(pair[1]));
        }
        return Collections.unmodifiableList(values);
    }

    public String getQueryParameter(String key) {
        if (key == null) throw new NullPointerException("key");
        for (String[] pair : queryPairs()) {
            if (decodeQueryPart(pair[0]).equals(key)) return decodeQueryPart(pair[1]);
        }
        return null;
    }

    public boolean getBooleanQueryParameter(String key, boolean defaultValue) {
        String value = getQueryParameter(key);
        if (value == null) return defaultValue;
        value = value.toLowerCase(Locale.ROOT);
        return !"false".equals(value) && !"0".equals(value);
    }

    private List<String[]> queryPairs() {
        List<String[]> pairs = new ArrayList<>();
        if (query == null) return pairs;
        for (String part : query.split("&", -1)) {
            if (part.isEmpty()) continue;
            int eq = part.indexOf('=');
            pairs.add(eq < 0 ? new String[] {part, ""} : new String[] {part.substring(0, eq), part.substring(eq + 1)});
        }
        return pairs;
    }

    // Android decodes '+' as a space in query parameters, but nowhere else.
    private static String decodeQueryPart(String s) { return decode(s.replace('+', ' ')); }

    public Builder buildUpon() {
        return new Builder().scheme(scheme).encodedAuthority(authority).encodedPath(path).encodedQuery(query).encodedFragment(fragment);
    }

    public static String encode(String s) { return encode(s, null); }

    public static String encode(String s, String allow) {
        if (s == null) return null;
        StringBuilder out = new StringBuilder();
        for (byte b : s.getBytes(StandardCharsets.UTF_8)) {
            char c = (char) (b & 0xff);
            boolean keep = (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
                || UNRESERVED.indexOf(c) >= 0 || (allow != null && c < 0x80 && allow.indexOf(c) >= 0);
            if (keep) out.append(c);
            else out.append('%').append(Character.toUpperCase(Character.forDigit((b >> 4) & 0xf, 16)))
                .append(Character.toUpperCase(Character.forDigit(b & 0xf, 16)));
        }
        return out.toString();
    }

    public static String decode(String s) {
        if (s == null) return null;
        if (s.indexOf('%') < 0) return s;
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        StringBuilder out = new StringBuilder();
        int i = 0;
        while (i < s.length()) {
            char c = s.charAt(i);
            int hi = i + 2 < s.length() && c == '%' ? Character.digit(s.charAt(i + 1), 16) : -1;
            int lo = hi >= 0 ? Character.digit(s.charAt(i + 2), 16) : -1;
            if (lo >= 0) {
                bytes.write((hi << 4) | lo);
                i += 3;
                continue;
            }
            if (bytes.size() > 0) {
                out.append(new String(bytes.toByteArray(), StandardCharsets.UTF_8));
                bytes.reset();
            }
            // A malformed escape decodes to U+FFFD, as on Android.
            out.append(c == '%' ? '�' : c);
            i++;
        }
        if (bytes.size() > 0) out.append(new String(bytes.toByteArray(), StandardCharsets.UTF_8));
        return out.toString();
    }

    @Override
    public String toString() { return uriString; }

    @Override
    public boolean equals(Object o) { return o instanceof Uri && uriString.equals(((Uri) o).uriString); }

    @Override
    public int hashCode() { return uriString.hashCode(); }

    @Override
    public int compareTo(Uri other) { return uriString.compareTo(other.uriString); }

    public static final class Builder {
        private String scheme;
        private String authority;
        private StringBuilder path = new StringBuilder();
        private StringBuilder query;
        private String fragment;

        public Builder() {}

        public Builder scheme(String scheme) { this.scheme = scheme; return this; }

        public Builder authority(String authority) { this.authority = authority == null ? null : encode(authority, "@:[]"); return this; }

        public Builder encodedAuthority(String authority) { this.authority = authority; return this; }

        public Builder path(String path) { this.path = new StringBuilder(path == null ? "" : encode(path, "/")); return this; }

        public Builder encodedPath(String path) { this.path = new StringBuilder(path == null ? "" : path); return this; }

        public Builder appendPath(String segment) { return appendEncodedPath(encode(segment)); }

        public Builder appendEncodedPath(String segment) {
            if (path.length() == 0 || path.charAt(path.length() - 1) != '/') path.append('/');
            path.append(segment.startsWith("/") ? segment.substring(1) : segment);
            return this;
        }

        public Builder query(String query) { this.query = query == null ? null : new StringBuilder(encode(query, "=&")); return this; }

        public Builder encodedQuery(String query) { this.query = query == null ? null : new StringBuilder(query); return this; }

        public Builder appendQueryParameter(String key, String value) {
            if (query == null) query = new StringBuilder();
            else query.append('&');
            query.append(encode(key)).append('=').append(encode(value));
            return this;
        }

        public Builder clearQuery() { query = null; return this; }

        public Builder fragment(String fragment) { this.fragment = fragment == null ? null : encode(fragment); return this; }

        public Builder encodedFragment(String fragment) { this.fragment = fragment; return this; }

        public Uri build() {
            StringBuilder s = new StringBuilder();
            if (scheme != null) s.append(scheme).append(':');
            if (authority != null) s.append("//").append(authority);
            if (authority != null && path.length() > 0 && path.charAt(0) != '/') s.append('/');
            s.append(path);
            if (query != null) s.append('?').append(query);
            if (fragment != null) s.append('#').append(fragment);
            return new Uri(s.toString());
        }

        @Override
        public String toString() { return build().toString(); }
    }
}
