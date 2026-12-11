package io.github.bassemzohdy.policymanager;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * JSON, as much of it as the client needs, so that the SDK has no
 * dependencies.
 *
 * <p>A JSON value is {@code null}, a {@link Boolean}, a {@link String}, a
 * {@link Number} ({@link Long} for an integer that fits, otherwise
 * {@link BigInteger} or {@link BigDecimal}), a {@link List} of values, or a
 * {@link Map} from strings to values in the order of the document.
 */
public final class Json {
    private static final int MAX_DEPTH = 512;

    private Json() {}

    /** Thrown for text that is not one JSON value, and for a value that JSON cannot carry. */
    public static final class JsonException extends IllegalArgumentException {
        private static final long serialVersionUID = 1L;

        JsonException(String message) {
            super(message);
        }
    }

    /** Reads exactly one JSON value. */
    public static Object parse(String text) {
        Parser p = new Parser(text);
        p.space();
        Object v = p.value(0);
        p.space();
        if (p.at < text.length()) {
            throw p.error("text after the value");
        }
        return v;
    }

    /** Writes a value. Accepts maps with string keys, collections, arrays of objects, strings, numbers, booleans and null. */
    public static String write(Object value) {
        StringBuilder out = new StringBuilder();
        write(out, value, 0);
        return out.toString();
    }

    /**
     * Whether two values are the same JSON value. Numbers are compared by
     * value, whatever their Java type; a number is never equal to a
     * boolean or to a string.
     */
    public static boolean same(Object a, Object b) {
        if (a == null || b == null) {
            return a == b;
        }
        if (a instanceof Number && b instanceof Number) {
            BigDecimal x = decimal((Number) a);
            BigDecimal y = decimal((Number) b);
            return x != null && y != null && x.compareTo(y) == 0;
        }
        if (a instanceof CharSequence && b instanceof CharSequence) {
            return a.toString().equals(b.toString());
        }
        if (a instanceof Boolean && b instanceof Boolean) {
            return a.equals(b);
        }
        if (a instanceof Map && b instanceof Map) {
            Map<?, ?> x = (Map<?, ?>) a;
            Map<?, ?> y = (Map<?, ?>) b;
            if (x.size() != y.size()) {
                return false;
            }
            for (Map.Entry<?, ?> e : x.entrySet()) {
                if (!y.containsKey(e.getKey()) || !same(e.getValue(), y.get(e.getKey()))) {
                    return false;
                }
            }
            return true;
        }
        List<?> x = list(a);
        List<?> y = list(b);
        if (x != null && y != null) {
            if (x.size() != y.size()) {
                return false;
            }
            for (int i = 0; i < x.size(); i++) {
                if (!same(x.get(i), y.get(i))) {
                    return false;
                }
            }
            return true;
        }
        return false;
    }

    private static List<?> list(Object v) {
        if (v instanceof List) {
            return (List<?>) v;
        }
        if (v instanceof Collection) {
            return new ArrayList<>((Collection<?>) v);
        }
        if (v instanceof Object[]) {
            return List.of((Object[]) v);
        }
        return null;
    }

    private static BigDecimal decimal(Number n) {
        if (n instanceof BigDecimal) {
            return (BigDecimal) n;
        }
        if (n instanceof BigInteger) {
            return new BigDecimal((BigInteger) n);
        }
        if (n instanceof Double || n instanceof Float) {
            double d = n.doubleValue();
            return Double.isNaN(d) || Double.isInfinite(d) ? null : BigDecimal.valueOf(d);
        }
        if (n instanceof Long || n instanceof Integer || n instanceof Short || n instanceof Byte) {
            return BigDecimal.valueOf(n.longValue());
        }
        try {
            return new BigDecimal(n.toString());
        } catch (NumberFormatException e) {
            return null;
        }
    }

    private static void write(StringBuilder out, Object v, int depth) {
        if (depth > MAX_DEPTH) {
            throw new JsonException("the value is nested too deeply, or contains itself");
        }
        if (v == null) {
            out.append("null");
        } else if (v instanceof CharSequence) {
            string(out, v.toString());
        } else if (v instanceof Boolean) {
            out.append(v.toString());
        } else if (v instanceof Number) {
            BigDecimal d = decimal((Number) v);
            if (d == null) {
                throw new JsonException("JSON has no number for " + v);
            }
            out.append(v instanceof Double || v instanceof Float || v instanceof BigDecimal ? d.toString() : d.toBigInteger().toString());
        } else if (v instanceof Map) {
            out.append('{');
            boolean first = true;
            for (Map.Entry<?, ?> e : ((Map<?, ?>) v).entrySet()) {
                if (!(e.getKey() instanceof String)) {
                    throw new JsonException("the name of a field must be a string, not " + e.getKey());
                }
                if (!first) {
                    out.append(',');
                }
                first = false;
                string(out, (String) e.getKey());
                out.append(':');
                write(out, e.getValue(), depth + 1);
            }
            out.append('}');
        } else {
            List<?> items = list(v);
            if (items == null) {
                throw new JsonException("JSON has no value for a " + v.getClass().getName());
            }
            out.append('[');
            for (int i = 0; i < items.size(); i++) {
                if (i > 0) {
                    out.append(',');
                }
                write(out, items.get(i), depth + 1);
            }
            out.append(']');
        }
    }

    private static void string(StringBuilder out, String s) {
        out.append('"');
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            switch (c) {
                case '"':
                    out.append("\\\"");
                    break;
                case '\\':
                    out.append("\\\\");
                    break;
                case '\n':
                    out.append("\\n");
                    break;
                case '\r':
                    out.append("\\r");
                    break;
                case '\t':
                    out.append("\\t");
                    break;
                default:
                    // Control characters, and surrogates without their pair, are escaped.
                    boolean lone = Character.isSurrogate(c)
                            && !(Character.isHighSurrogate(c) && i + 1 < s.length() && Character.isLowSurrogate(s.charAt(i + 1)))
                            && !(Character.isLowSurrogate(c) && i > 0 && Character.isHighSurrogate(s.charAt(i - 1)));
                    if (c < 0x20 || lone) {
                        out.append(String.format("\\u%04x", (int) c));
                    } else {
                        out.append(c);
                    }
            }
        }
        out.append('"');
    }

    private static final class Parser {
        final String s;
        int at;

        Parser(String s) {
            this.s = s;
        }

        JsonException error(String what) {
            return new JsonException("not JSON at character " + at + ": " + what);
        }

        void space() {
            while (at < s.length()) {
                char c = s.charAt(at);
                if (c != ' ' && c != '\t' && c != '\n' && c != '\r') {
                    return;
                }
                at++;
            }
        }

        Object value(int depth) {
            if (depth > MAX_DEPTH) {
                throw error("nested too deeply");
            }
            if (at >= s.length()) {
                throw error("the text ends where a value should be");
            }
            char c = s.charAt(at);
            switch (c) {
                case '{':
                    return object(depth);
                case '[':
                    return array(depth);
                case '"':
                    return string();
                case 't':
                    return word("true", Boolean.TRUE);
                case 'f':
                    return word("false", Boolean.FALSE);
                case 'n':
                    return word("null", null);
                default:
                    if (c == '-' || (c >= '0' && c <= '9')) {
                        return number();
                    }
                    throw error("unexpected character");
            }
        }

        Object word(String word, Object v) {
            if (!s.startsWith(word, at)) {
                throw error("unexpected word");
            }
            at += word.length();
            return v;
        }

        Map<String, Object> object(int depth) {
            Map<String, Object> m = new LinkedHashMap<>();
            at++;
            space();
            if (at < s.length() && s.charAt(at) == '}') {
                at++;
                return m;
            }
            for (;;) {
                space();
                if (at >= s.length() || s.charAt(at) != '"') {
                    throw error("the name of a field should be here");
                }
                String name = string();
                space();
                if (at >= s.length() || s.charAt(at) != ':') {
                    throw error("a colon should be here");
                }
                at++;
                space();
                m.put(name, value(depth + 1));
                space();
                if (at < s.length() && s.charAt(at) == ',') {
                    at++;
                    continue;
                }
                if (at < s.length() && s.charAt(at) == '}') {
                    at++;
                    return m;
                }
                throw error("a comma or the end of the object should be here");
            }
        }

        List<Object> array(int depth) {
            List<Object> l = new ArrayList<>();
            at++;
            space();
            if (at < s.length() && s.charAt(at) == ']') {
                at++;
                return l;
            }
            for (;;) {
                space();
                l.add(value(depth + 1));
                space();
                if (at < s.length() && s.charAt(at) == ',') {
                    at++;
                    continue;
                }
                if (at < s.length() && s.charAt(at) == ']') {
                    at++;
                    return l;
                }
                throw error("a comma or the end of the array should be here");
            }
        }

        String string() {
            StringBuilder out = new StringBuilder();
            at++;
            for (;;) {
                if (at >= s.length()) {
                    throw error("the text ends inside a string");
                }
                char c = s.charAt(at++);
                if (c == '"') {
                    return out.toString();
                }
                if (c < 0x20) {
                    throw error("a control character inside a string");
                }
                if (c != '\\') {
                    out.append(c);
                    continue;
                }
                if (at >= s.length()) {
                    throw error("the text ends inside a string");
                }
                char e = s.charAt(at++);
                switch (e) {
                    case '"':
                    case '\\':
                    case '/':
                        out.append(e);
                        break;
                    case 'b':
                        out.append('\b');
                        break;
                    case 'f':
                        out.append('\f');
                        break;
                    case 'n':
                        out.append('\n');
                        break;
                    case 'r':
                        out.append('\r');
                        break;
                    case 't':
                        out.append('\t');
                        break;
                    case 'u':
                        if (at + 4 > s.length()) {
                            throw error("an escape that is cut short");
                        }
                        int code = 0;
                        for (int i = 0; i < 4; i++) {
                            int digit = Character.digit(s.charAt(at++), 16);
                            if (digit < 0) {
                                throw error("an escape that is not four hexadecimal digits");
                            }
                            code = code * 16 + digit;
                        }
                        out.append((char) code);
                        break;
                    default:
                        throw error("an unknown escape");
                }
            }
        }

        Number number() {
            int start = at;
            if (s.charAt(at) == '-') {
                at++;
            }
            int digits = digits();
            if (digits == 0 || (digits > 1 && s.charAt(at - digits) == '0')) {
                throw error("not a number");
            }
            boolean integer = true;
            if (at < s.length() && s.charAt(at) == '.') {
                integer = false;
                at++;
                if (digits() == 0) {
                    throw error("not a number");
                }
            }
            if (at < s.length() && (s.charAt(at) == 'e' || s.charAt(at) == 'E')) {
                integer = false;
                at++;
                if (at < s.length() && (s.charAt(at) == '+' || s.charAt(at) == '-')) {
                    at++;
                }
                if (digits() == 0) {
                    throw error("not a number");
                }
            }
            String text = s.substring(start, at);
            if (text.length() > 1000) {
                throw error("a number with more than 1000 characters");
            }
            if (!integer) {
                try {
                    return new BigDecimal(text);
                } catch (NumberFormatException e) {
                    throw error("a number that is out of range");
                }
            }
            if (text.length() <= 18) {
                return Long.parseLong(text);
            }
            BigInteger big = new BigInteger(text);
            return big.bitLength() < 64 ? (Number) big.longValueExact() : big;
        }

        int digits() {
            int n = 0;
            while (at < s.length() && s.charAt(at) >= '0' && s.charAt(at) <= '9') {
                at++;
                n++;
            }
            return n;
        }
    }
}
