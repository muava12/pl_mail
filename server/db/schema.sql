--
-- PostgreSQL database dump
--

\restrict cfa1cw5niuiergsyD7G6cbNwkDWq42CfnPaDrD8nNgDwd7ex3qp6dbbHGAcvNLV

-- Dumped from database version 18.7
-- Dumped by pg_dump version 18.7

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

--
-- Name: btree_gist; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS btree_gist WITH SCHEMA public;


--
-- Name: EXTENSION btree_gist; Type: COMMENT; Schema: -; Owner: -
--

COMMENT ON EXTENSION btree_gist IS 'support for indexing common datatypes in GiST';


--
-- Name: pg_trgm; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;


--
-- Name: EXTENSION pg_trgm; Type: COMMENT; Schema: -; Owner: -
--

COMMENT ON EXTENSION pg_trgm IS 'text similarity measurement and index searching based on trigrams';


--
-- Name: vector; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS vector WITH SCHEMA public;


--
-- Name: EXTENSION vector; Type: COMMENT; Schema: -; Owner: -
--

COMMENT ON EXTENSION vector IS 'vector data type and ivfflat and hnsw access methods';


--
-- Name: plmail_embed_distance(real[], real[]); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.plmail_embed_distance(a real[], b real[]) RETURNS double precision
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
    AS $$
        SELECT (a::vector) <=> (b::vector)
    $$;


--
-- Name: plmail_jmap_change_log_sequence(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.plmail_jmap_change_log_sequence() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        PERFORM pg_advisory_xact_lock(1246576976, NEW.account_id);
        NEW.sequence := nextval(pg_get_serial_sequence('jmap_change_log', 'sequence'));
        RETURN NEW;
    END
    $$;


--
-- Name: plmail_message_binned(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.plmail_message_binned() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        -- A message arriving can only take a thread out of the bin, so
        -- only a thread that is in it needs looking at.
        IF TG_OP IN ('INSERT', 'UPDATE') AND NEW.thread_id IS NOT NULL
           AND EXISTS (SELECT 1 FROM message_thread WHERE id = NEW.thread_id AND binned) THEN
            PERFORM plmail_refresh_thread_binned(ARRAY[NEW.thread_id::bigint]);
        END IF;

        -- A message leaving can put the rest of its thread in the bin.
        IF TG_OP IN ('DELETE', 'UPDATE') AND OLD.thread_id IS NOT NULL THEN
            PERFORM plmail_refresh_thread_binned(ARRAY[OLD.thread_id::bigint]);
        END IF;

        RETURN NULL;
    END
    $$;


--
-- Name: plmail_message_binned_deleted(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.plmail_message_binned_deleted() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        PERFORM plmail_refresh_thread_binned(ARRAY(
            SELECT DISTINCT c.thread_id
              FROM gone c
             WHERE c.thread_id IS NOT NULL
        ));
        RETURN NULL;
    END
    $$;


--
-- Name: plmail_message_label_binned(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.plmail_message_label_binned() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        PERFORM plmail_refresh_thread_binned(ARRAY(
            SELECT DISTINCT m.thread_id
              FROM changed c
              JOIN label l ON l.id = c.label_id AND l.role = 'trash'
              JOIN message m ON m.id = c.message_id
             WHERE m.thread_id IS NOT NULL
        ));
        RETURN NULL;
    END
    $$;


--
-- Name: plmail_message_search_vector(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.plmail_message_search_vector() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    body text;
BEGIN
    -- Not indexed yet: the rebuild's job, not this update's.
    IF TG_OP = 'UPDATE' AND NEW.search_vector IS NULL THEN
        RETURN NEW;
    END IF;

    body := left(coalesce(NEW.body_html_text, NEW.body_text, ''), 200000);

    NEW.search_vector :=
        setweight(to_tsvector('english', coalesce(NEW.subject, '')), 'A') ||
        setweight(to_tsvector('english', coalesce(NEW.from_name, '')), 'B') ||
        setweight(to_tsvector('english', coalesce(NEW.from_address, '')), 'B') ||
        setweight(to_tsvector('english', body), 'C') ||
        setweight(to_tsvector('simple', plmail_token_parts(
            coalesce(NEW.subject, '') || ' ' ||
            coalesce(NEW.from_name, '') || ' ' ||
            coalesce(NEW.from_address, '') || ' ' ||
            body
        )), 'D');

    RETURN NEW;
END
$$;


--
-- Name: plmail_refresh_thread_binned(bigint[]); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.plmail_refresh_thread_binned(thread_ids bigint[]) RETURNS void
    LANGUAGE sql
    AS $$
        UPDATE message_thread t
           SET binned = s.binned
          FROM (
              SELECT c.id,
                     EXISTS (
                         SELECT 1 FROM thread_label tl
                         JOIN label l ON l.id = tl.label_id
                         WHERE tl.message_thread_id = c.id AND l.role = 'trash'
                     )
                     AND NOT EXISTS (
                         SELECT 1 FROM message m
                         WHERE m.thread_id = c.id
                           AND NOT EXISTS (
                               SELECT 1 FROM message_label ml
                               JOIN label l ON l.id = ml.label_id
                               WHERE ml.message_id = m.id AND l.role = 'trash'
                           )
                     ) AS binned
                FROM message_thread c
               WHERE c.id = ANY (thread_ids)
          ) s
         WHERE t.id = s.id
           AND t.binned IS DISTINCT FROM s.binned
    $$;


--
-- Name: plmail_thread_label_binned(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.plmail_thread_label_binned() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        PERFORM plmail_refresh_thread_binned(ARRAY(
            SELECT DISTINCT c.message_thread_id
              FROM changed c
              JOIN label l ON l.id = c.label_id AND l.role = 'trash'
        ));
        RETURN NULL;
    END
    $$;


--
-- Name: plmail_token_parts(text); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.plmail_token_parts(input text) RETURNS text
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
    AS $$
    SELECT coalesce(
        (
            SELECT string_agg(translate(m[1], './@-_:+', '       '), ' ')
            FROM regexp_matches(input, '[A-Za-z0-9]+(?:[._@:+-][A-Za-z0-9]+)+', 'g') AS m
        ),
        ''
    )
$$;


SET default_tablespace = '';

SET default_table_access_method = heap;

--
-- Name: account; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.account (
    id integer NOT NULL,
    name character varying(255) DEFAULT NULL::character varying,
    imap_host character varying(255),
    imap_port integer,
    imap_encryption character varying(20),
    username character varying(255) NOT NULL,
    password text,
    smtp_host character varying(255) DEFAULT NULL::character varying,
    smtp_port integer,
    smtp_encryption character varying(20) DEFAULT NULL::character varying,
    auth_type character varying(20) NOT NULL,
    oauth_provider character varying(255) DEFAULT NULL::character varying,
    oauth_access_token text,
    oauth_refresh_token text,
    oauth_token_expiry timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    mail_enabled boolean DEFAULT true CONSTRAINT account_is_active_not_null NOT NULL,
    last_synced_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL,
    is_primary boolean NOT NULL,
    email character varying(255) DEFAULT NULL::character varying,
    gmail_history_id character varying(255) DEFAULT NULL::character varying,
    gmail_watch_expiry timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    gmail_watch_resource_name character varying(512) DEFAULT NULL::character varying,
    settings jsonb DEFAULT '{}'::jsonb NOT NULL,
    gmail_last_push_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    oauth_last_refresh_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    oauth_last_refresh_error text,
    sort_order integer DEFAULT 0 NOT NULL,
    graph_delta_links json NOT NULL,
    graph_immutable_ids boolean,
    push_enabled boolean DEFAULT false NOT NULL,
    graph_subscription_id character varying(255) DEFAULT NULL::character varying,
    graph_subscription_client_state character varying(128) DEFAULT NULL::character varying,
    graph_subscription_expires_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    color_index integer DEFAULT 0 NOT NULL,
    gmail_history_advanced_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    oauth_granted_scopes text,
    export_refused_reason text,
    last_sync_error text,
    sync_failure_count integer DEFAULT 0 NOT NULL,
    imap_server_alert text,
    full_resync_count integer DEFAULT 0 NOT NULL,
    last_full_resync_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    oauth_granted_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    oauth_prior_grant_hours integer,
    smtp_password text,
    incoming_protocol character varying(10) DEFAULT 'imap'::character varying NOT NULL,
    sync_interval_minutes integer DEFAULT 15 NOT NULL,
    last_polled_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    calendar_enabled boolean DEFAULT true NOT NULL,
    contacts_enabled boolean DEFAULT true NOT NULL,
    send_enabled boolean DEFAULT true NOT NULL,
    custom_color character varying(7) DEFAULT NULL::character varying,
    smtp_username character varying(255) DEFAULT NULL::character varying,
    tasks_enabled boolean DEFAULT false NOT NULL,
    nickname character varying(40) DEFAULT NULL::character varying,
    gmail_collected_by_id integer
);


--
-- Name: account_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.account ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.account_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: address_book; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.address_book (
    id integer NOT NULL,
    remote_id character varying(1024) NOT NULL,
    name character varying(120) NOT NULL,
    is_read_only boolean DEFAULT false NOT NULL,
    sync_token text,
    last_synced_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    last_sync_error text,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL,
    integration_id integer,
    account_id integer
);


--
-- Name: address_book_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.address_book ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.address_book_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: address_key; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.address_key (
    id integer NOT NULL,
    usr_id integer NOT NULL,
    user_key_id integer NOT NULL,
    fingerprint character varying(64) NOT NULL,
    public_key text NOT NULL,
    private_key text NOT NULL,
    token text NOT NULL,
    origin character varying(16) NOT NULL,
    status character varying(16) NOT NULL,
    expires_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    revocation_certificate text,
    first_used_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    revoked_public_key text
);


--
-- Name: address_key_binding; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.address_key_binding (
    id integer NOT NULL,
    address_key_id integer NOT NULL,
    email character varying(255) NOT NULL,
    is_primary boolean NOT NULL
);


--
-- Name: address_key_binding_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.address_key_binding ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.address_key_binding_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: address_key_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.address_key ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.address_key_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: ai_backfill_state; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.ai_backfill_state (
    id integer NOT NULL,
    singleton integer DEFAULT 1 NOT NULL,
    status character varying(16) DEFAULT 'idle'::character varying NOT NULL,
    pause_reason character varying(32) DEFAULT NULL::character varying,
    model character varying(128) DEFAULT NULL::character varying,
    mailboxes jsonb DEFAULT '{}'::jsonb NOT NULL,
    failures integer DEFAULT 0 NOT NULL,
    empty_batches integer DEFAULT 0 NOT NULL,
    last_error character varying(32) DEFAULT NULL::character varying,
    started_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    last_progress_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    finished_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    interactive_seen_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: ai_backfill_state_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.ai_backfill_state ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.ai_backfill_state_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: ai_call_metric; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.ai_call_metric (
    id integer NOT NULL,
    feature character varying(32) NOT NULL,
    model character varying(128) NOT NULL,
    prompt_tokens integer,
    prompt_duration_ns bigint,
    eval_tokens integer,
    eval_duration_ns bigint,
    load_duration_ns bigint,
    total_duration_ns bigint,
    succeeded boolean NOT NULL,
    error_kind character varying(32) DEFAULT NULL::character varying,
    created_at timestamp(0) without time zone NOT NULL
);


--
-- Name: ai_call_metric_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.ai_call_metric ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.ai_call_metric_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: ai_settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.ai_settings (
    id integer NOT NULL,
    singleton integer DEFAULT 1 NOT NULL,
    is_enabled boolean DEFAULT false NOT NULL,
    base_url character varying(255) DEFAULT NULL::character varying,
    api_token text,
    chat_model character varying(128) DEFAULT NULL::character varying,
    embedding_model character varying(128) DEFAULT NULL::character varying,
    embedding_dimensions integer,
    search_enabled boolean DEFAULT false NOT NULL,
    categorisation_enabled boolean DEFAULT false NOT NULL,
    writing_help_enabled boolean DEFAULT false NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    summary_enabled boolean DEFAULT false NOT NULL,
    prompt_reply text,
    prompt_shorten text,
    prompt_formal text,
    prompt_proofread text,
    prompt_summary text,
    prompt_categorise text,
    prompt_language text,
    chat_keep_alive character varying(16) DEFAULT '5m'::character varying,
    embedding_keep_alive character varying(16) DEFAULT '5m'::character varying,
    search_query_instruction text,
    semantic_min_similarity double precision DEFAULT 0.42 NOT NULL,
    hold_until_classified boolean DEFAULT true NOT NULL,
    hold_max_seconds integer DEFAULT 60 NOT NULL,
    provider character varying(16) DEFAULT 'ollama'::character varying NOT NULL,
    headers text,
    embedding_own_connection boolean DEFAULT false NOT NULL,
    embedding_provider character varying(16) DEFAULT 'ollama'::character varying NOT NULL,
    embedding_base_url character varying(255) DEFAULT NULL::character varying,
    embedding_api_token text,
    embedding_headers text,
    contact_help_enabled boolean DEFAULT false NOT NULL,
    categorise_backlog_days integer DEFAULT 30 NOT NULL,
    translation_enabled boolean DEFAULT false NOT NULL,
    prompt_translation text
);


--
-- Name: ai_settings_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.ai_settings ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.ai_settings_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: api_token; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.api_token (
    id integer NOT NULL,
    name character varying(100) NOT NULL,
    token_hash character varying(64) NOT NULL,
    hint character varying(16) NOT NULL,
    last_used_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    revoked_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL
);


--
-- Name: api_token_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.api_token ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.api_token_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: backfill_run; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.backfill_run (
    id integer NOT NULL,
    task_name character varying(64) NOT NULL,
    time_window character varying(16) DEFAULT NULL::character varying,
    state character varying(16) NOT NULL,
    queued_at timestamp(0) without time zone NOT NULL,
    started_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    last_output_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    finished_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    exit_code integer,
    output text DEFAULT ''::text NOT NULL,
    failure_reason text,
    requested_by_id integer
);


--
-- Name: backfill_run_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.backfill_run ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.backfill_run_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: background_job; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.background_job (
    id integer NOT NULL,
    usr_id integer NOT NULL,
    kind character varying(32) NOT NULL,
    state character varying(16) DEFAULT 'queued'::character varying NOT NULL,
    total integer DEFAULT 0 NOT NULL,
    processed integer DEFAULT 0 NOT NULL,
    view json NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    finished_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    failure_reason text,
    last_progress_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone NOT NULL,
    updated_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone NOT NULL
);


--
-- Name: background_job_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.background_job ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.background_job_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: booking_page; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.booking_page (
    id integer NOT NULL,
    name character varying(120) NOT NULL,
    description text,
    token_digest character varying(64) NOT NULL,
    is_enabled boolean DEFAULT true NOT NULL,
    time_zone character varying(64) DEFAULT 'UTC'::character varying NOT NULL,
    weekdays jsonb DEFAULT '[]'::jsonb NOT NULL,
    start_minute smallint DEFAULT 540 NOT NULL,
    end_minute smallint DEFAULT 1020 NOT NULL,
    slot_minutes smallint DEFAULT 30 NOT NULL,
    buffer_minutes smallint DEFAULT 0 NOT NULL,
    notice_minutes integer DEFAULT 120 NOT NULL,
    horizon_days integer DEFAULT 30 NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL,
    calendar_id integer NOT NULL
);


--
-- Name: booking_page_calendar; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.booking_page_calendar (
    booking_page_id integer NOT NULL,
    calendar_id integer NOT NULL
);


--
-- Name: booking_page_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.booking_page ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.booking_page_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: cache_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.cache_items (
    item_id character varying(255) NOT NULL,
    item_data bytea NOT NULL,
    item_lifetime integer,
    item_time integer NOT NULL
);


--
-- Name: calendar; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.calendar (
    id integer NOT NULL,
    name character varying(120) NOT NULL,
    color character varying(7) DEFAULT '#2563eb'::character varying NOT NULL,
    time_zone character varying(64),
    role character varying(20) DEFAULT 'custom'::character varying NOT NULL,
    is_visible boolean DEFAULT true NOT NULL,
    is_default boolean DEFAULT false NOT NULL,
    is_read_only boolean DEFAULT false NOT NULL,
    sort_order integer DEFAULT 0 NOT NULL,
    remote_id text DEFAULT NULL::character varying,
    sync_token text,
    settings jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL,
    account_id integer,
    integration_id integer,
    last_synced_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    last_sync_error text,
    push_channel_id text DEFAULT NULL::character varying,
    push_resource_id text DEFAULT NULL::character varying,
    push_secret character varying(128) DEFAULT NULL::character varying,
    push_expires_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    sync_failure_count integer DEFAULT 0 NOT NULL,
    sync_backoff_until timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    remote_id_hash text GENERATED ALWAYS AS (md5(remote_id)) STORED,
    push_channel_id_hash text GENERATED ALWAYS AS (md5(push_channel_id)) STORED,
    sync_token_rejections integer DEFAULT 0 NOT NULL
);


--
-- Name: calendar_alert_delivery; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.calendar_alert_delivery (
    id integer NOT NULL,
    event_id integer NOT NULL,
    usr_id integer NOT NULL,
    alert_key character varying(255) NOT NULL,
    recurrence_id timestamp(0) without time zone NOT NULL,
    trigger_at timestamp(0) without time zone NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: calendar_alert_delivery_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.calendar_alert_delivery ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.calendar_alert_delivery_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: calendar_booking; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.calendar_booking (
    id integer NOT NULL,
    starts_at timestamp(0) without time zone NOT NULL,
    ends_at timestamp(0) without time zone NOT NULL,
    booker_name character varying(120) NOT NULL,
    booker_email character varying(255) NOT NULL,
    note text,
    booker_time_zone character varying(64) DEFAULT 'UTC'::character varying NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    booking_page_id integer NOT NULL,
    usr_id integer NOT NULL,
    event_id integer NOT NULL
);


--
-- Name: calendar_booking_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.calendar_booking ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.calendar_booking_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: calendar_change_log; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.calendar_change_log (
    sequence integer NOT NULL,
    user_id integer NOT NULL,
    calendar_id integer NOT NULL,
    event_id integer,
    event_uid text,
    change_kind character varying(16) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: calendar_change_log_sequence_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.calendar_change_log ALTER COLUMN sequence ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.calendar_change_log_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: calendar_event; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.calendar_event (
    id integer NOT NULL,
    uid text NOT NULL,
    sequence integer DEFAULT 0 NOT NULL,
    starts_at timestamp(0) without time zone NOT NULL,
    ends_at timestamp(0) without time zone NOT NULL,
    time_zone character varying(64) DEFAULT NULL::character varying,
    is_all_day boolean DEFAULT false NOT NULL,
    title text,
    location text,
    status character varying(16) DEFAULT 'confirmed'::character varying NOT NULL,
    privacy character varying(16) DEFAULT 'public'::character varying NOT NULL,
    kind character varying(24) DEFAULT NULL::character varying,
    source character varying(20) DEFAULT 'manual'::character varying NOT NULL,
    confidence smallint DEFAULT 100 NOT NULL,
    is_recurring boolean DEFAULT false NOT NULL,
    recurrence_until timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    is_user_edited boolean DEFAULT false NOT NULL,
    dedup_key_version smallint DEFAULT 1 NOT NULL,
    jscalendar jsonb DEFAULT '{}'::jsonb NOT NULL,
    remote_id text DEFAULT NULL::character varying,
    remote_etag text DEFAULT NULL::character varying,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    calendar_id integer NOT NULL,
    usr_id integer NOT NULL,
    sync_state character varying(20) DEFAULT 'clean'::character varying NOT NULL,
    synced_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    remote_instances jsonb DEFAULT '{}'::jsonb NOT NULL,
    my_participation character varying(16) DEFAULT NULL::character varying,
    uid_hash text GENERATED ALWAYS AS (md5(uid)) STORED
);


--
-- Name: COLUMN calendar_event.my_participation; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.calendar_event.my_participation IS 'The owner''s own RSVP, projected from jscalendar.participants. NULL means this is not an invitation addressed to them and is always drawn.';


--
-- Name: calendar_event_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.calendar_event ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.calendar_event_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: calendar_event_occurrence; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.calendar_event_occurrence (
    id integer NOT NULL,
    recurrence_id timestamp(0) without time zone NOT NULL,
    starts_at timestamp(0) without time zone NOT NULL,
    ends_at timestamp(0) without time zone NOT NULL,
    is_override boolean DEFAULT false NOT NULL,
    cancelled boolean DEFAULT false NOT NULL,
    span tsrange GENERATED ALWAYS AS (tsrange(starts_at, ends_at, '[)'::text)) STORED,
    event_id integer NOT NULL,
    calendar_id integer NOT NULL,
    usr_id integer NOT NULL
);


--
-- Name: calendar_event_occurrence_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.calendar_event_occurrence ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.calendar_event_occurrence_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: calendar_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.calendar ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.calendar_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: calendar_share_link; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.calendar_share_link (
    id integer NOT NULL,
    name character varying(120) NOT NULL,
    token_digest character varying(64) NOT NULL,
    details jsonb DEFAULT '[]'::jsonb NOT NULL,
    window_mode character varying(16) DEFAULT 'rolling'::character varying NOT NULL,
    rolling_days integer DEFAULT 14 NOT NULL,
    starts_on date,
    ends_on date,
    revoked_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    last_viewed_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL
);


--
-- Name: calendar_share_link_calendar; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.calendar_share_link_calendar (
    share_link_id integer NOT NULL,
    calendar_id integer NOT NULL
);


--
-- Name: calendar_share_link_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.calendar_share_link ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.calendar_share_link_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: category_report; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.category_report (
    id integer NOT NULL,
    usr_id integer NOT NULL,
    message_id integer NOT NULL,
    filed character varying(16) NOT NULL,
    should_be character varying(16) NOT NULL,
    gmail character varying(16) DEFAULT NULL::character varying,
    rules character varying(16) DEFAULT NULL::character varying,
    rules_signal character varying(64) DEFAULT NULL::character varying,
    model character varying(16) DEFAULT NULL::character varying,
    source character varying(16) NOT NULL,
    bulk_headers character varying(255) NOT NULL,
    from_address character varying(320) NOT NULL,
    from_name character varying(255) NOT NULL,
    subject text NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    filed_message character varying(16) DEFAULT NULL::character varying,
    pinned boolean DEFAULT false NOT NULL,
    override_provider boolean DEFAULT false NOT NULL,
    ai_asked boolean DEFAULT false NOT NULL,
    has_plain_text boolean DEFAULT false NOT NULL,
    list_id character varying(255) DEFAULT NULL::character varying,
    handled_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    updated_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone NOT NULL
);


--
-- Name: category_report_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.category_report ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.category_report_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: client_error; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.client_error (
    id integer NOT NULL,
    fingerprint character varying(40) NOT NULL,
    kind character varying(32) NOT NULL,
    message text NOT NULL,
    source character varying(500) DEFAULT NULL::character varying,
    line integer,
    column_number integer,
    stack text,
    url character varying(500) DEFAULT NULL::character varying,
    user_agent character varying(255) DEFAULT NULL::character varying,
    occurrences integer DEFAULT 1 NOT NULL,
    first_seen_at timestamp(0) without time zone NOT NULL,
    last_seen_at timestamp(0) without time zone NOT NULL
);


--
-- Name: client_error_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.client_error ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.client_error_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: contact; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.contact (
    id integer NOT NULL,
    email character varying(320) NOT NULL,
    display_name text,
    frequency integer NOT NULL,
    first_seen_at timestamp(0) without time zone NOT NULL,
    last_seen_at timestamp(0) without time zone NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL,
    is_correspondent boolean DEFAULT false NOT NULL
);


--
-- Name: contact_certificate; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.contact_certificate (
    id integer NOT NULL,
    usr_id integer NOT NULL,
    email character varying(255) NOT NULL,
    fingerprint character varying(64) NOT NULL,
    certificate text NOT NULL,
    verified boolean DEFAULT false NOT NULL,
    status character varying(16) NOT NULL,
    subject character varying(255) NOT NULL,
    issuer character varying(255) NOT NULL,
    not_before timestamp(0) without time zone NOT NULL,
    not_after timestamp(0) without time zone NOT NULL,
    first_seen_at timestamp(0) without time zone NOT NULL,
    last_seen_at timestamp(0) without time zone NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: contact_certificate_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.contact_certificate ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.contact_certificate_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: contact_change_log; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.contact_change_log (
    sequence integer NOT NULL,
    user_id integer NOT NULL,
    contact_id integer,
    address_book_id integer,
    change_kind character varying(16) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: contact_change_log_sequence_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.contact_change_log ALTER COLUMN sequence ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.contact_change_log_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: contact_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.contact ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.contact_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: contact_key; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.contact_key (
    id integer NOT NULL,
    usr_id integer NOT NULL,
    email character varying(255) NOT NULL,
    fingerprint character varying(64) NOT NULL,
    public_key text NOT NULL,
    origin character varying(16) NOT NULL,
    status character varying(16) NOT NULL,
    pinned boolean DEFAULT false NOT NULL,
    expires_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    first_seen_at timestamp(0) without time zone NOT NULL,
    last_seen_at timestamp(0) without time zone NOT NULL,
    encrypt character varying(8) DEFAULT 'auto'::character varying NOT NULL,
    sign character varying(8) DEFAULT 'auto'::character varying NOT NULL,
    scheme character varying(16) DEFAULT 'pgp-mime'::character varying NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    origin_host character varying(253) DEFAULT NULL::character varying
);


--
-- Name: contact_key_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.contact_key ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.contact_key_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: contacts_contact; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.contacts_contact (
    id integer NOT NULL,
    uid text NOT NULL,
    href text DEFAULT NULL::character varying,
    etag text DEFAULT NULL::character varying,
    vcard text,
    remote_resource text,
    sync_state character varying(20) DEFAULT 'clean'::character varying NOT NULL,
    display_name text NOT NULL,
    given_name text DEFAULT NULL::character varying,
    family_name text DEFAULT NULL::character varying,
    name_prefix text DEFAULT NULL::character varying,
    middle_name text DEFAULT NULL::character varying,
    name_suffix text DEFAULT NULL::character varying,
    phonetic_given_name text DEFAULT NULL::character varying,
    phonetic_middle_name text DEFAULT NULL::character varying,
    phonetic_family_name text DEFAULT NULL::character varying,
    nickname text DEFAULT NULL::character varying,
    company text DEFAULT NULL::character varying,
    phonetic_company text DEFAULT NULL::character varying,
    department text DEFAULT NULL::character varying,
    job_title text DEFAULT NULL::character varying,
    office_location text DEFAULT NULL::character varying,
    birthday character varying(10) DEFAULT NULL::character varying,
    dates json DEFAULT '[]'::json NOT NULL,
    relations json DEFAULT '[]'::json NOT NULL,
    urls json DEFAULT '[]'::json NOT NULL,
    ims json DEFAULT '[]'::json NOT NULL,
    custom_fields json DEFAULT '[]'::json NOT NULL,
    notes text,
    tags json NOT NULL,
    photo_path character varying(255) DEFAULT NULL::character varying,
    photo_dirty boolean DEFAULT false NOT NULL,
    photo_version character varying(2048) DEFAULT NULL::character varying,
    source character varying(32) NOT NULL,
    trashed_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL,
    address_book_id integer
);


--
-- Name: contacts_contact_address; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.contacts_contact_address (
    id integer NOT NULL,
    label character varying(32) NOT NULL,
    street text DEFAULT NULL::character varying,
    city text DEFAULT NULL::character varying,
    region text DEFAULT NULL::character varying,
    postcode text DEFAULT NULL::character varying,
    country text DEFAULT NULL::character varying,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    contact_id integer NOT NULL
);


--
-- Name: contacts_contact_address_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.contacts_contact_address ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.contacts_contact_address_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: contacts_contact_email; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.contacts_contact_email (
    id integer NOT NULL,
    email character varying(320) NOT NULL,
    label character varying(32) NOT NULL,
    is_primary boolean NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    contact_id integer NOT NULL
);


--
-- Name: contacts_contact_email_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.contacts_contact_email ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.contacts_contact_email_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: contacts_contact_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.contacts_contact ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.contacts_contact_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: contacts_contact_merge_record; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.contacts_contact_merge_record (
    id integer NOT NULL,
    merged_ids json NOT NULL,
    snapshot json NOT NULL,
    merged_at timestamp(0) without time zone NOT NULL,
    undo_until timestamp(0) without time zone NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL,
    kept_contact_id integer
);


--
-- Name: contacts_contact_merge_record_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.contacts_contact_merge_record ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.contacts_contact_merge_record_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: contacts_contact_phone; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.contacts_contact_phone (
    id integer NOT NULL,
    phone text NOT NULL,
    label character varying(32) NOT NULL,
    is_primary boolean NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    contact_id integer NOT NULL
);


--
-- Name: contacts_contact_phone_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.contacts_contact_phone ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.contacts_contact_phone_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: contacts_contact_relation; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.contacts_contact_relation (
    id integer NOT NULL,
    rel_type character varying(32) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    owner_contact_id integer NOT NULL,
    related_contact_id integer NOT NULL
);


--
-- Name: contacts_contact_relation_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.contacts_contact_relation ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.contacts_contact_relation_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: demo_visit; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.demo_visit (
    id integer NOT NULL,
    visitor_hash character varying(64) DEFAULT NULL::character varying,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: demo_visit_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.demo_visit ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.demo_visit_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: doctrine_migration_versions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.doctrine_migration_versions (
    version character varying(191) NOT NULL,
    executed_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    execution_time integer
);


--
-- Name: email_alias; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.email_alias (
    id integer NOT NULL,
    address character varying(320) NOT NULL,
    display_name character varying(255) DEFAULT NULL::character varying,
    status character varying(20) NOT NULL,
    source character varying(20) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    account_id integer NOT NULL
);


--
-- Name: email_alias_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.email_alias ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.email_alias_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: event_proposal; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.event_proposal (
    id integer NOT NULL,
    title text NOT NULL,
    starts_at timestamp(0) without time zone NOT NULL,
    ends_at timestamp(0) without time zone NOT NULL,
    is_all_day boolean DEFAULT false NOT NULL,
    time_zone character varying(64) DEFAULT NULL::character varying,
    confidence smallint DEFAULT 0 NOT NULL,
    source_sentence text NOT NULL,
    dedup_key_hash character(64) NOT NULL,
    detector character varying(32) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL,
    message_id integer NOT NULL
);


--
-- Name: event_proposal_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.event_proposal ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.event_proposal_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: event_source_link; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.event_source_link (
    id integer NOT NULL,
    extractor character varying(64) NOT NULL,
    confidence smallint DEFAULT 0 NOT NULL,
    dedup_key text NOT NULL,
    applied boolean DEFAULT true NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    event_id integer NOT NULL,
    message_id integer NOT NULL,
    message_part_id integer,
    hold_reason character varying(32) DEFAULT NULL::character varying
);


--
-- Name: event_source_link_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.event_source_link ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.event_source_link_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: event_suppression; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.event_suppression (
    id integer NOT NULL,
    dedup_key_hash character(64) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: event_suppression_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.event_suppression ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.event_suppression_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: fcm_config; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.fcm_config (
    id integer NOT NULL,
    singleton integer DEFAULT 1 NOT NULL,
    is_enabled boolean NOT NULL,
    service_account_json text,
    project_id character varying(255) DEFAULT NULL::character varying,
    client_email character varying(255) DEFAULT NULL::character varying,
    application_id character varying(255) DEFAULT NULL::character varying,
    api_key character varying(255) DEFAULT NULL::character varying,
    sender_id character varying(64) DEFAULT NULL::character varying,
    android_package character varying(255) DEFAULT NULL::character varying,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: fcm_config_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.fcm_config ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.fcm_config_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: gmail_skipped_message; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.gmail_skipped_message (
    id integer NOT NULL,
    gmail_id character varying(64) NOT NULL,
    reason character varying(20) NOT NULL,
    label_ids json NOT NULL,
    headers json NOT NULL,
    skipped_at timestamp(0) without time zone NOT NULL,
    account_id integer NOT NULL,
    status smallint
);


--
-- Name: gmail_skipped_message_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.gmail_skipped_message ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.gmail_skipped_message_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: inbox_category; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.inbox_category (
    id integer NOT NULL,
    usr_id integer NOT NULL,
    name character varying(40) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: inbox_category_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.inbox_category ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.inbox_category_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: insight_report; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.insight_report (
    id integer NOT NULL,
    reported_by_id integer,
    account_id integer,
    message_id integer,
    from_address text,
    from_name text,
    subject text,
    received_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    body_text text,
    note text,
    handled_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: insight_report_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.insight_report ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.insight_report_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: integration; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.integration (
    id integer NOT NULL,
    provider character varying(32) NOT NULL,
    name character varying(100) NOT NULL,
    base_url character varying(512) DEFAULT NULL::character varying,
    username character varying(255) DEFAULT NULL::character varying,
    secret text,
    secret_hint character varying(16) DEFAULT NULL::character varying,
    oauth_access_token text,
    oauth_refresh_token text,
    oauth_token_expiry timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    is_active boolean NOT NULL,
    settings jsonb NOT NULL,
    last_checked_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    last_error text,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL,
    oauth_granted_scopes text
);


--
-- Name: integration_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.integration ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.integration_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: integration_provider_config; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.integration_provider_config (
    id integer NOT NULL,
    provider character varying(32) NOT NULL,
    is_enabled boolean NOT NULL,
    base_url character varying(512) DEFAULT NULL::character varying,
    client_id character varying(255) DEFAULT NULL::character varying,
    client_secret text,
    settings jsonb NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: integration_provider_config_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.integration_provider_config ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.integration_provider_config_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: integration_trusted_host; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.integration_trusted_host (
    id integer NOT NULL,
    host character varying(253) NOT NULL,
    allow_http boolean NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: integration_trusted_host_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.integration_trusted_host ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.integration_trusted_host_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: jmap_change_log; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.jmap_change_log (
    sequence integer NOT NULL,
    account_id integer NOT NULL,
    object_type character varying(32) NOT NULL,
    entity_id character varying(64) NOT NULL,
    change_type character varying(16) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: jmap_change_log_sequence_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.jmap_change_log ALTER COLUMN sequence ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.jmap_change_log_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: jmap_push_subscription; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.jmap_push_subscription (
    id integer NOT NULL,
    device_client_id character varying(255) NOT NULL,
    url text,
    p256dh character varying(255) DEFAULT NULL::character varying,
    auth character varying(255) DEFAULT NULL::character varying,
    types json,
    expires timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    verification_code character varying(64) DEFAULT NULL::character varying,
    verified boolean NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    failure_count integer NOT NULL,
    usr_id integer NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    transport character varying(16) DEFAULT 'webpush'::character varying NOT NULL,
    fcm_token text,
    arrivals_only boolean DEFAULT false NOT NULL
);


--
-- Name: jmap_push_subscription_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.jmap_push_subscription ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.jmap_push_subscription_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: key_publication; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.key_publication (
    id integer NOT NULL,
    address_key_id integer NOT NULL,
    host character varying(253) NOT NULL,
    email character varying(255) NOT NULL,
    state character varying(16) NOT NULL,
    checked_at timestamp(0) without time zone NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: key_publication_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.key_publication ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.key_publication_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: label; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.label (
    id integer NOT NULL,
    name character varying(255) NOT NULL,
    role character varying(50) DEFAULT NULL::character varying,
    color character varying(30) DEFAULT NULL::character varying,
    is_visible boolean DEFAULT true NOT NULL,
    sort_order integer,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer CONSTRAINT label_account_id_not_null NOT NULL,
    parent_id integer
);


--
-- Name: label_binding; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.label_binding (
    id integer NOT NULL,
    gmail_label_id character varying(255) DEFAULT NULL::character varying,
    graph_folder_id character varying(512) DEFAULT NULL::character varying,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    label_id integer NOT NULL,
    account_id integer NOT NULL,
    mailbox_id integer,
    graph_category_id character varying(255) DEFAULT NULL::character varying,
    jmap_mailbox_id character varying(255) DEFAULT NULL::character varying
);


--
-- Name: COLUMN label_binding.graph_category_id; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.label_binding.graph_category_id IS 'Exchange master category id. Deliberately not graph_folder_id, which GraphLabelPolicy reads to mean "this label is a folder".';


--
-- Name: label_binding_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.label_binding ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.label_binding_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: label_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.label ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.label_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: log_entry; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.log_entry (
    id integer NOT NULL,
    channel character varying(64) NOT NULL,
    level integer NOT NULL,
    level_name character varying(32) NOT NULL,
    message text NOT NULL,
    context json,
    source character varying(64) DEFAULT NULL::character varying,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: log_entry_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.log_entry ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.log_entry_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: log_settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.log_settings (
    id integer NOT NULL,
    singleton integer DEFAULT 1 NOT NULL,
    minimum_level character varying(16) DEFAULT NULL::character varying,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: log_settings_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.log_settings ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.log_settings_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: mail_insight; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mail_insight (
    id integer NOT NULL,
    kind character varying(32) NOT NULL,
    title character varying(255) NOT NULL,
    payload json NOT NULL,
    happens_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    extractor character varying(32) NOT NULL,
    dedupe_key character varying(160) NOT NULL,
    dismissed_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    account_id integer NOT NULL,
    thread_id integer,
    message_id integer
);


--
-- Name: mail_insight_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.mail_insight ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.mail_insight_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: mail_provider_config; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mail_provider_config (
    id integer NOT NULL,
    provider character varying(32) NOT NULL,
    client_id character varying(255) DEFAULT NULL::character varying,
    client_secret text,
    settings jsonb NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    push_verification_token text
);


--
-- Name: mail_provider_config_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.mail_provider_config ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.mail_provider_config_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: mail_rule; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mail_rule (
    id integer NOT NULL,
    name character varying(255) NOT NULL,
    conditions jsonb DEFAULT '{}'::jsonb NOT NULL,
    actions jsonb DEFAULT '[]'::jsonb NOT NULL,
    is_enabled boolean DEFAULT true NOT NULL,
    sort_order integer DEFAULT 0 NOT NULL,
    stop_processing boolean DEFAULT false NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL,
    account_id integer,
    run_state character varying(16) DEFAULT 'idle'::character varying NOT NULL,
    run_processed integer DEFAULT 0 NOT NULL,
    run_started_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    run_finished_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone
);


--
-- Name: mail_rule_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.mail_rule ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.mail_rule_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: mail_template; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mail_template (
    id integer NOT NULL,
    usr_id integer NOT NULL,
    account_id integer,
    folder_id integer,
    name character varying(255) NOT NULL,
    subject character varying(255) DEFAULT NULL::character varying,
    body text NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: mail_template_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.mail_template ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.mail_template_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: mailbox; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mailbox (
    id integer NOT NULL,
    name character varying(255) NOT NULL,
    full_path character varying(500) NOT NULL,
    delimiter character varying(5) DEFAULT NULL::character varying,
    special_use character varying(50) DEFAULT NULL::character varying,
    uid_validity bigint,
    last_seen_uid integer,
    total_messages integer,
    unread_messages integer,
    is_sync_enabled boolean NOT NULL,
    synced_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    account_id integer NOT NULL,
    is_idle_enabled boolean NOT NULL,
    swept_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    missing_since timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    missing_syncs integer DEFAULT 0 NOT NULL,
    failed_uid integer,
    failed_uid_attempts integer DEFAULT 0 NOT NULL,
    is_selectable boolean DEFAULT true NOT NULL,
    import_floor_uid integer,
    import_total integer,
    import_remaining integer,
    import_page_attempts integer DEFAULT 0 NOT NULL,
    mirrors_other_folders boolean DEFAULT false NOT NULL,
    keywords_allowed boolean,
    unstored_uids json DEFAULT '{}'::json NOT NULL,
    recovers_mail boolean DEFAULT false NOT NULL
);


--
-- Name: mailbox_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.mailbox ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.mailbox_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: message; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.message (
    id integer NOT NULL,
    imap_uid integer,
    message_id text,
    subject text,
    from_address text DEFAULT NULL::character varying,
    from_name text,
    to_addresses json,
    cc_addresses json,
    bcc_addresses json,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    sent_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    received_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    seen_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    starred_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    in_reply_to json,
    thread_references json,
    size integer,
    has_attachments boolean NOT NULL,
    synced_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    flags json NOT NULL,
    body_text text,
    body_html text,
    mailbox_id integer,
    thread_id integer,
    cancelled boolean NOT NULL,
    gmail_id character varying(255) DEFAULT NULL::character varying,
    gmail_label_ids json,
    body_html_safe text,
    account_id integer NOT NULL,
    category character varying(255) DEFAULT NULL::character varying,
    headers json,
    graph_id character varying(512) DEFAULT NULL::character varying,
    raw_path character varying(255) DEFAULT NULL::character varying,
    provider_thread_key character varying(255) DEFAULT NULL::character varying,
    submission_send_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    submission_cancelled_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    vanished_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    flags_touched_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    priority character varying(10) DEFAULT NULL::character varying,
    read_receipt_requested boolean,
    read_receipt_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    send_claimed_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    bounced_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    bounce_status character varying(16) DEFAULT NULL::character varying,
    bounce_recipient character varying(320) DEFAULT NULL::character varying,
    bounce_diagnostic text,
    ai_category character varying(255) DEFAULT NULL::character varying,
    ai_categorised_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    gmail_carrier_account_id integer,
    copies_confirmed_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    category_held_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    category_released_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    ai_queue_ms integer,
    ai_call_ms integer,
    ai_load_ms integer,
    provider_accepted_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    arrived_by character varying(10) DEFAULT NULL::character varying,
    arrived_in character varying(10) DEFAULT NULL::character varying,
    crypto character varying(32) DEFAULT NULL::character varying,
    signature_state character varying(16) DEFAULT NULL::character varying,
    signer character varying(255) DEFAULT NULL::character varying,
    rule_category_id integer,
    sealed_draft boolean DEFAULT false NOT NULL,
    outgoing_seal json,
    plaintext_source character varying(8) DEFAULT 'none'::character varying NOT NULL,
    send_failed_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    send_failure character varying(20) DEFAULT NULL::character varying,
    send_retrying_since timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    send_unconfirmed_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    jmap_id character varying(255) DEFAULT NULL::character varying,
    graph_categories json,
    server_email_id character varying(100) DEFAULT NULL::character varying,
    rfc822_size integer,
    body_html_text text,
    search_vector tsvector,
    preview text,
    preview_key smallint,
    image_size character varying(8) DEFAULT NULL::character varying,
    image_edge smallint,
    image_quality smallint,
    sender_verified boolean,
    pinned_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    pinned_until timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    snoozed_until timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    placed_by_headers boolean DEFAULT false NOT NULL,
    rule_builtin_category character varying(255) DEFAULT NULL::character varying,
    rule_builtin_rule_id integer,
    labels_touched_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone
);


--
-- Name: message_embedding; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.message_embedding (
    message_id integer NOT NULL,
    embedding real[] NOT NULL,
    dimensions integer NOT NULL,
    model character varying(128) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL
);


--
-- Name: message_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.message ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.message_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: message_label; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.message_label (
    message_id integer NOT NULL,
    label_id integer NOT NULL
);


--
-- Name: message_location; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.message_location (
    id integer NOT NULL,
    imap_uid integer,
    message_id integer NOT NULL,
    mailbox_id integer NOT NULL,
    server_flags json
);


--
-- Name: message_location_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.message_location ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.message_location_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: message_part; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.message_part (
    id integer NOT NULL,
    content_type text NOT NULL,
    filename text DEFAULT NULL::character varying,
    content_id text DEFAULT NULL::character varying,
    disposition character varying(255) NOT NULL,
    size integer,
    storage_path text,
    is_inline boolean NOT NULL,
    message_id integer NOT NULL,
    sealed boolean DEFAULT false NOT NULL,
    sender_key_fingerprint character varying(64) DEFAULT NULL::character varying,
    key_checked boolean DEFAULT false NOT NULL,
    original_storage_path text,
    original_size integer
);


--
-- Name: message_part_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.message_part ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.message_part_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: message_thread; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.message_thread (
    id integer CONSTRAINT message_thread_id_not_null1 NOT NULL,
    subject text,
    last_message_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    message_count integer NOT NULL,
    unread_count integer NOT NULL,
    category character varying(255) DEFAULT NULL::character varying,
    starred_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    account_id integer NOT NULL,
    threading_method character varying(255) NOT NULL,
    normalized_subject text NOT NULL,
    attachment_count integer NOT NULL,
    snoozed_until timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    provider_thread_key character varying(255) DEFAULT NULL::character varying,
    listed_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    category_pinned_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    user_category_id integer,
    binned boolean DEFAULT false NOT NULL,
    category_decided_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    pinned_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    pinned_until timestamp(0) without time zone DEFAULT NULL::timestamp without time zone
);


--
-- Name: message_thread_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.message_thread ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.message_thread_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: message_translation; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.message_translation (
    message_id integer NOT NULL,
    target_language character varying(16) NOT NULL,
    translation text NOT NULL,
    source_language character varying(16) DEFAULT NULL::character varying,
    source_hash character varying(64) NOT NULL,
    model character varying(128) NOT NULL,
    prompt_hash character varying(64) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL
);


--
-- Name: messenger_messages; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.messenger_messages (
    id bigint NOT NULL,
    body text NOT NULL,
    headers text NOT NULL,
    queue_name character varying(190) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    available_at timestamp(0) without time zone NOT NULL,
    delivered_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone
);


--
-- Name: messenger_messages_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.messenger_messages ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.messenger_messages_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: oidc_config; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.oidc_config (
    id integer NOT NULL,
    singleton integer DEFAULT 1 NOT NULL,
    issuer character varying(255) DEFAULT NULL::character varying,
    client_id character varying(255) DEFAULT NULL::character varying,
    client_secret text,
    button_label character varying(64) DEFAULT NULL::character varying,
    scopes character varying(255) DEFAULT NULL::character varying,
    auto_create boolean DEFAULT false NOT NULL,
    require_verified_email boolean DEFAULT true NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    password_login_disabled boolean DEFAULT false NOT NULL
);


--
-- Name: oidc_config_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.oidc_config ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.oidc_config_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: pop3_uidl; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.pop3_uidl (
    id integer NOT NULL,
    account_id integer NOT NULL,
    uidl character varying(70) NOT NULL,
    stored_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    attempts integer DEFAULT 0 NOT NULL,
    message_id integer
);


--
-- Name: pop3_uidl_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.pop3_uidl ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.pop3_uidl_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: process_heartbeat; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.process_heartbeat (
    id integer NOT NULL,
    type character varying(64) NOT NULL,
    beat_key character varying(128) NOT NULL,
    pid integer,
    last_beat_at timestamp(0) without time zone NOT NULL,
    meta json
);


--
-- Name: process_heartbeat_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.process_heartbeat ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.process_heartbeat_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: purged_copy; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.purged_copy (
    id integer NOT NULL,
    purged_at timestamp(0) without time zone NOT NULL,
    uid_validity bigint,
    message_id text,
    rfc822_size integer,
    server_email_id character varying(100) DEFAULT NULL::character varying,
    imap_uid integer NOT NULL,
    mailbox_id integer NOT NULL
);


--
-- Name: purged_copy_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.purged_copy ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.purged_copy_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: push_delivery; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.push_delivery (
    id integer NOT NULL,
    usr_id integer NOT NULL,
    device_client_id character varying(255) NOT NULL,
    transport character varying(16) NOT NULL,
    payload_type character varying(64) DEFAULT NULL::character varying,
    outcome character varying(24) NOT NULL,
    detail character varying(128) DEFAULT NULL::character varying,
    latency_ms integer NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: push_delivery_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.push_delivery ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.push_delivery_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: rememberme_token; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.rememberme_token (
    series character varying(88) NOT NULL,
    value character varying(88) NOT NULL,
    lastused timestamp(0) without time zone NOT NULL,
    class character varying(100) DEFAULT ''::character varying NOT NULL,
    username character varying(200) NOT NULL
);


--
-- Name: sender_picture; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sender_picture (
    id integer NOT NULL,
    kind character varying(16) NOT NULL,
    subject character varying(320) NOT NULL,
    status character varying(16) NOT NULL,
    file character varying(80) DEFAULT NULL::character varying,
    origin character varying(512) DEFAULT NULL::character varying,
    checked_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    claimed_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    last_seen_at timestamp(0) without time zone NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: sender_picture_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.sender_picture ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.sender_picture_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: sender_picture_settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sender_picture_settings (
    id integer NOT NULL,
    singleton integer DEFAULT 1 NOT NULL,
    lookups_enabled boolean DEFAULT false NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    libravatar_enabled boolean DEFAULT false NOT NULL
);


--
-- Name: sender_picture_settings_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.sender_picture_settings ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.sender_picture_settings_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: smime_certificate; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.smime_certificate (
    id integer NOT NULL,
    usr_id integer NOT NULL,
    user_key_id integer NOT NULL,
    fingerprint character varying(64) NOT NULL,
    certificate text NOT NULL,
    chain text NOT NULL,
    private_key text NOT NULL,
    addresses json NOT NULL,
    subject character varying(255) NOT NULL,
    issuer character varying(255) NOT NULL,
    not_before timestamp(0) without time zone NOT NULL,
    not_after timestamp(0) without time zone NOT NULL,
    status character varying(16) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: smime_certificate_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.smime_certificate ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.smime_certificate_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: task; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task (
    id integer NOT NULL,
    task_list_id integer NOT NULL,
    usr_id integer NOT NULL,
    parent_id integer,
    occurrence_of_id integer,
    uid text NOT NULL,
    uid_hash text GENERATED ALWAYS AS (md5(uid)) STORED,
    title text NOT NULL,
    notes text,
    status character varying(20) DEFAULT 'needs-action'::character varying NOT NULL,
    completed_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    due_date date,
    due_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    start_date date,
    start_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    time_zone character varying(64) DEFAULT NULL::character varying,
    priority smallint DEFAULT 0 NOT NULL,
    reminder_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    recurrence_rule text,
    "position" integer DEFAULT 0 NOT NULL,
    sync_state character varying(20) DEFAULT 'clean'::character varying NOT NULL,
    remote_id text,
    remote_id_hash text GENERATED ALWAYS AS (md5(remote_id)) STORED,
    remote_etag text,
    remote_payload text,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: task_alert_delivery; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_alert_delivery (
    id integer NOT NULL,
    task_id integer NOT NULL,
    usr_id integer NOT NULL,
    reminder_at timestamp(0) without time zone NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: task_alert_delivery_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.task_alert_delivery ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.task_alert_delivery_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: task_attachment; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_attachment (
    id integer NOT NULL,
    task_id integer NOT NULL,
    usr_id integer NOT NULL,
    filename text NOT NULL,
    content_type character varying(255) DEFAULT NULL::character varying,
    size bigint,
    stored_name character varying(64) DEFAULT NULL::character varying,
    external_url text,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: task_attachment_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.task_attachment ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.task_attachment_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: task_change_log; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_change_log (
    sequence integer NOT NULL,
    user_id integer NOT NULL,
    task_list_id integer NOT NULL,
    task_id integer,
    change_kind character varying(16) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: task_change_log_sequence_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.task_change_log ALTER COLUMN sequence ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.task_change_log_sequence_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: task_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.task ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.task_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: task_list; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_list (
    id integer NOT NULL,
    usr_id integer NOT NULL,
    account_id integer,
    integration_id integer,
    name character varying(120) NOT NULL,
    color character varying(7) DEFAULT '#2563eb'::character varying NOT NULL,
    is_default boolean DEFAULT false NOT NULL,
    is_read_only boolean DEFAULT false NOT NULL,
    sort_order integer DEFAULT 0 NOT NULL,
    remote_id text,
    remote_id_hash text GENERATED ALWAYS AS (md5(remote_id)) STORED,
    sync_token text,
    last_synced_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    last_sync_error text,
    sync_failure_count integer DEFAULT 0 NOT NULL,
    sync_backoff_until timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: task_list_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.task_list ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.task_list_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: template_folder; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.template_folder (
    id integer NOT NULL,
    usr_id integer NOT NULL,
    account_id integer,
    parent_id integer,
    name character varying(255) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: template_folder_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.template_folder ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.template_folder_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: thread_label; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.thread_label (
    message_thread_id integer NOT NULL,
    label_id integer NOT NULL
);


--
-- Name: thread_summary; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.thread_summary (
    thread_id integer NOT NULL,
    summary text NOT NULL,
    source_hash character varying(64) NOT NULL,
    model character varying(128) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    prompt_hash character varying(64) NOT NULL,
    full_context boolean DEFAULT false NOT NULL
);


--
-- Name: trusted_device; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.trusted_device (
    id integer NOT NULL,
    token_hash character varying(64) NOT NULL,
    firewall character varying(64) NOT NULL,
    label character varying(120) NOT NULL,
    user_agent text,
    ip_address character varying(45) DEFAULT NULL::character varying,
    last_used_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    expires_at timestamp(0) without time zone NOT NULL,
    revoked_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL
);


--
-- Name: trusted_device_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.trusted_device ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.trusted_device_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: trusted_image_sender; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.trusted_image_sender (
    id integer NOT NULL,
    usr_id integer NOT NULL,
    address character varying(320) NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: trusted_image_sender_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.trusted_image_sender ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.trusted_image_sender_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: unified_inbox; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.unified_inbox (
    id integer NOT NULL,
    name character varying(40) DEFAULT NULL::character varying,
    icon character varying(40) NOT NULL,
    "position" integer NOT NULL,
    is_other boolean DEFAULT false NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    usr_id integer NOT NULL
);


--
-- Name: unified_inbox_account; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.unified_inbox_account (
    id integer NOT NULL,
    inbox_id integer NOT NULL,
    account_id integer NOT NULL
);


--
-- Name: unified_inbox_account_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.unified_inbox_account ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.unified_inbox_account_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: unified_inbox_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.unified_inbox ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.unified_inbox_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: update_check; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.update_check (
    id integer NOT NULL,
    singleton integer DEFAULT 1 NOT NULL,
    channel character varying(16) DEFAULT NULL::character varying,
    checked_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    error text,
    status jsonb,
    notified_revision character varying(64) DEFAULT NULL::character varying,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: update_check_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.update_check ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.update_check_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: upgrade_task_run; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.upgrade_task_run (
    id integer NOT NULL,
    name character varying(128) NOT NULL,
    started_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    completed_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    attempts integer DEFAULT 0 NOT NULL,
    last_error text
);


--
-- Name: upgrade_task_run_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.upgrade_task_run ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.upgrade_task_run_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: uploaded_blob; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.uploaded_blob (
    id integer NOT NULL,
    path character varying(255) NOT NULL,
    content_type character varying(255) NOT NULL,
    size integer NOT NULL,
    created_at timestamp(0) without time zone NOT NULL,
    account_id integer NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: uploaded_blob_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.uploaded_blob ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.uploaded_blob_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: user; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public."user" (
    id integer NOT NULL,
    email character varying(180) NOT NULL,
    roles json NOT NULL,
    password character varying(255) NOT NULL,
    avatar character varying(255) DEFAULT NULL::character varying,
    name_first character varying(255) NOT NULL,
    name_last character varying(255) NOT NULL,
    last_login timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL,
    deleted_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    appearance_theme character varying(16) DEFAULT 'paper'::character varying NOT NULL,
    appearance_accent character varying(7) DEFAULT '#7d6b4f'::character varying NOT NULL,
    appearance_pane_alpha double precision DEFAULT 1 NOT NULL,
    appearance_pane_blur smallint DEFAULT 0 NOT NULL,
    appearance_radius double precision DEFAULT 0.75 NOT NULL,
    appearance_density character varying(16) DEFAULT 'comfortable'::character varying NOT NULL,
    appearance_background_kind character varying(16) DEFAULT 'theme'::character varying NOT NULL,
    appearance_background_preset character varying(32) DEFAULT NULL::character varying,
    appearance_background_file character varying(128) DEFAULT NULL::character varying,
    appearance_background_solid character varying(7) DEFAULT NULL::character varying,
    appearance_scrim_alpha double precision DEFAULT 0 NOT NULL,
    appearance_ink_color character varying(7) DEFAULT NULL::character varying,
    appearance_ink_muted character varying(7) DEFAULT NULL::character varying,
    appearance_ink_faint character varying(7) DEFAULT NULL::character varying,
    appearance_main_tint character varying(7) DEFAULT NULL::character varying,
    appearance_main_alpha double precision,
    locale character varying(16) DEFAULT NULL::character varying,
    appearance_layout character varying(16) DEFAULT 'flat'::character varying NOT NULL,
    settings jsonb DEFAULT '{}'::jsonb NOT NULL,
    totp_secret text,
    totp_confirmed_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    backup_codes jsonb DEFAULT '[]'::jsonb NOT NULL,
    timezone character varying(64) DEFAULT NULL::character varying,
    appearance_font_family character varying(16) DEFAULT 'system'::character varying NOT NULL,
    appearance_font_scale double precision DEFAULT 1 NOT NULL,
    appearance_sidebar_density character varying(16) DEFAULT NULL::character varying,
    appearance_list_density character varying(16) DEFAULT NULL::character varying,
    appearance_reading_density character varying(16) DEFAULT NULL::character varying,
    appearance_logo_style character varying(16) DEFAULT 'berry'::character varying NOT NULL,
    appearance_logo_linked boolean DEFAULT true NOT NULL,
    appearance_motion character varying(16) DEFAULT 'full'::character varying NOT NULL,
    signature character varying(255) DEFAULT NULL::character varying,
    appearance_popover_alpha double precision DEFAULT 1 NOT NULL,
    ai_search_off boolean DEFAULT false NOT NULL,
    ai_categorise_off boolean DEFAULT false NOT NULL,
    ai_writing_help_off boolean DEFAULT false NOT NULL,
    ai_system_prompt text DEFAULT ''::text NOT NULL,
    ai_about_me text DEFAULT ''::text NOT NULL,
    ai_reply_context character varying(16) DEFAULT 'message'::character varying NOT NULL,
    ai_summary_off boolean DEFAULT false NOT NULL,
    deactivated_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    email_at_deletion character varying(180) DEFAULT NULL::character varying,
    category_source character varying(16) DEFAULT 'rules'::character varying NOT NULL,
    category_override_provider boolean DEFAULT false NOT NULL,
    appearance_logo_motif character varying(16) DEFAULT 'wax-seal'::character varying NOT NULL,
    appearance_logo_original boolean DEFAULT true NOT NULL,
    category_tabs boolean DEFAULT true NOT NULL,
    kdf_salt character varying(64) DEFAULT NULL::character varying,
    kdf_iterations integer,
    password_change_required boolean DEFAULT false NOT NULL,
    oidc_issuer character varying(255) DEFAULT NULL::character varying,
    oidc_subject character varying(255) DEFAULT NULL::character varying,
    category_disabled json DEFAULT '[]'::json NOT NULL,
    category_tab_order json DEFAULT '[]'::json NOT NULL,
    keyring_root character varying(16) DEFAULT 'password'::character varying NOT NULL,
    passphrase_salt character varying(64) DEFAULT NULL::character varying,
    passphrase_iterations integer,
    ai_contact_help_off boolean DEFAULT false NOT NULL,
    appearance_logo_custom character varying(16) DEFAULT NULL::character varying,
    appearance_logo_custom_active boolean DEFAULT false NOT NULL,
    appearance_action_buttons character varying(16) DEFAULT 'icons'::character varying NOT NULL,
    message_list_layout character varying(16) DEFAULT 'fit'::character varying NOT NULL,
    message_list_preview character varying(16) DEFAULT 'one'::character varying NOT NULL,
    message_list_attachments character varying(16) DEFAULT 'icon'::character varying NOT NULL,
    message_list_labels character varying(16) DEFAULT 'line'::character varying NOT NULL,
    message_list_sender character varying(16) DEFAULT 'everyone'::character varying NOT NULL,
    message_list_date character varying(16) DEFAULT 'smart'::character varying NOT NULL,
    message_list_message_count boolean DEFAULT true NOT NULL,
    message_list_replied boolean DEFAULT false NOT NULL,
    message_list_star character varying(16) DEFAULT 'hover'::character varying NOT NULL,
    message_list_avatars boolean DEFAULT true NOT NULL,
    message_list_account_corner boolean DEFAULT true NOT NULL,
    message_list_unread_emphasis character varying(16) DEFAULT 'standard'::character varying NOT NULL,
    message_list_tab_unread_count boolean DEFAULT true NOT NULL,
    ai_translation_off boolean DEFAULT false NOT NULL,
    ai_translate_into character varying(16) DEFAULT NULL::character varying
);


--
-- Name: user_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public."user" ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.user_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: user_key; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.user_key (
    id integer NOT NULL,
    usr_id integer NOT NULL,
    wrapped text NOT NULL,
    status character varying(16) NOT NULL,
    locked_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: user_key_copy; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.user_key_copy (
    id integer NOT NULL,
    user_key_id integer NOT NULL,
    kind character varying(16) NOT NULL,
    wrapped text NOT NULL,
    label character varying(100) DEFAULT NULL::character varying,
    last_used_at timestamp(0) without time zone DEFAULT NULL::timestamp without time zone,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: user_key_copy_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.user_key_copy ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.user_key_copy_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: user_key_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.user_key ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.user_key_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: worker_settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.worker_settings (
    id integer NOT NULL,
    singleton integer DEFAULT 1 NOT NULL,
    mail_concurrency integer,
    created_at timestamp(0) without time zone NOT NULL,
    updated_at timestamp(0) without time zone NOT NULL
);


--
-- Name: worker_settings_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.worker_settings ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.worker_settings_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: account account_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account
    ADD CONSTRAINT account_pkey PRIMARY KEY (id);


--
-- Name: address_book address_book_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.address_book
    ADD CONSTRAINT address_book_pkey PRIMARY KEY (id);


--
-- Name: address_key_binding address_key_binding_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.address_key_binding
    ADD CONSTRAINT address_key_binding_pkey PRIMARY KEY (id);


--
-- Name: address_key address_key_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.address_key
    ADD CONSTRAINT address_key_pkey PRIMARY KEY (id);


--
-- Name: ai_backfill_state ai_backfill_state_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ai_backfill_state
    ADD CONSTRAINT ai_backfill_state_pkey PRIMARY KEY (id);


--
-- Name: ai_call_metric ai_call_metric_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ai_call_metric
    ADD CONSTRAINT ai_call_metric_pkey PRIMARY KEY (id);


--
-- Name: ai_settings ai_settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ai_settings
    ADD CONSTRAINT ai_settings_pkey PRIMARY KEY (id);


--
-- Name: api_token api_token_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.api_token
    ADD CONSTRAINT api_token_pkey PRIMARY KEY (id);


--
-- Name: backfill_run backfill_run_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.backfill_run
    ADD CONSTRAINT backfill_run_pkey PRIMARY KEY (id);


--
-- Name: background_job background_job_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.background_job
    ADD CONSTRAINT background_job_pkey PRIMARY KEY (id);


--
-- Name: booking_page_calendar booking_page_calendar_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.booking_page_calendar
    ADD CONSTRAINT booking_page_calendar_pkey PRIMARY KEY (booking_page_id, calendar_id);


--
-- Name: booking_page booking_page_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.booking_page
    ADD CONSTRAINT booking_page_pkey PRIMARY KEY (id);


--
-- Name: cache_items cache_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cache_items
    ADD CONSTRAINT cache_items_pkey PRIMARY KEY (item_id);


--
-- Name: calendar_alert_delivery calendar_alert_delivery_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_alert_delivery
    ADD CONSTRAINT calendar_alert_delivery_pkey PRIMARY KEY (id);


--
-- Name: calendar_booking calendar_booking_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_booking
    ADD CONSTRAINT calendar_booking_pkey PRIMARY KEY (id);


--
-- Name: calendar_change_log calendar_change_log_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_change_log
    ADD CONSTRAINT calendar_change_log_pkey PRIMARY KEY (sequence);


--
-- Name: calendar_event_occurrence calendar_event_occurrence_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_event_occurrence
    ADD CONSTRAINT calendar_event_occurrence_pkey PRIMARY KEY (id);


--
-- Name: calendar_event calendar_event_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_event
    ADD CONSTRAINT calendar_event_pkey PRIMARY KEY (id);


--
-- Name: calendar calendar_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar
    ADD CONSTRAINT calendar_pkey PRIMARY KEY (id);


--
-- Name: calendar_share_link_calendar calendar_share_link_calendar_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_share_link_calendar
    ADD CONSTRAINT calendar_share_link_calendar_pkey PRIMARY KEY (share_link_id, calendar_id);


--
-- Name: calendar_share_link calendar_share_link_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_share_link
    ADD CONSTRAINT calendar_share_link_pkey PRIMARY KEY (id);


--
-- Name: category_report category_report_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.category_report
    ADD CONSTRAINT category_report_pkey PRIMARY KEY (id);


--
-- Name: client_error client_error_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.client_error
    ADD CONSTRAINT client_error_pkey PRIMARY KEY (id);


--
-- Name: contact_certificate contact_certificate_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contact_certificate
    ADD CONSTRAINT contact_certificate_pkey PRIMARY KEY (id);


--
-- Name: contact_change_log contact_change_log_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contact_change_log
    ADD CONSTRAINT contact_change_log_pkey PRIMARY KEY (sequence);


--
-- Name: contact_key contact_key_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contact_key
    ADD CONSTRAINT contact_key_pkey PRIMARY KEY (id);


--
-- Name: contact contact_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contact
    ADD CONSTRAINT contact_pkey PRIMARY KEY (id);


--
-- Name: contacts_contact_address contacts_contact_address_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact_address
    ADD CONSTRAINT contacts_contact_address_pkey PRIMARY KEY (id);


--
-- Name: contacts_contact_email contacts_contact_email_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact_email
    ADD CONSTRAINT contacts_contact_email_pkey PRIMARY KEY (id);


--
-- Name: contacts_contact_merge_record contacts_contact_merge_record_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact_merge_record
    ADD CONSTRAINT contacts_contact_merge_record_pkey PRIMARY KEY (id);


--
-- Name: contacts_contact_phone contacts_contact_phone_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact_phone
    ADD CONSTRAINT contacts_contact_phone_pkey PRIMARY KEY (id);


--
-- Name: contacts_contact contacts_contact_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact
    ADD CONSTRAINT contacts_contact_pkey PRIMARY KEY (id);


--
-- Name: contacts_contact_relation contacts_contact_relation_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact_relation
    ADD CONSTRAINT contacts_contact_relation_pkey PRIMARY KEY (id);


--
-- Name: demo_visit demo_visit_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.demo_visit
    ADD CONSTRAINT demo_visit_pkey PRIMARY KEY (id);


--
-- Name: doctrine_migration_versions doctrine_migration_versions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.doctrine_migration_versions
    ADD CONSTRAINT doctrine_migration_versions_pkey PRIMARY KEY (version);


--
-- Name: email_alias email_alias_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.email_alias
    ADD CONSTRAINT email_alias_pkey PRIMARY KEY (id);


--
-- Name: event_proposal event_proposal_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.event_proposal
    ADD CONSTRAINT event_proposal_pkey PRIMARY KEY (id);


--
-- Name: event_source_link event_source_link_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.event_source_link
    ADD CONSTRAINT event_source_link_pkey PRIMARY KEY (id);


--
-- Name: event_suppression event_suppression_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.event_suppression
    ADD CONSTRAINT event_suppression_pkey PRIMARY KEY (id);


--
-- Name: fcm_config fcm_config_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.fcm_config
    ADD CONSTRAINT fcm_config_pkey PRIMARY KEY (id);


--
-- Name: gmail_skipped_message gmail_skipped_message_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.gmail_skipped_message
    ADD CONSTRAINT gmail_skipped_message_pkey PRIMARY KEY (id);


--
-- Name: inbox_category inbox_category_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.inbox_category
    ADD CONSTRAINT inbox_category_pkey PRIMARY KEY (id);


--
-- Name: insight_report insight_report_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.insight_report
    ADD CONSTRAINT insight_report_pkey PRIMARY KEY (id);


--
-- Name: integration integration_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.integration
    ADD CONSTRAINT integration_pkey PRIMARY KEY (id);


--
-- Name: integration_provider_config integration_provider_config_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.integration_provider_config
    ADD CONSTRAINT integration_provider_config_pkey PRIMARY KEY (id);


--
-- Name: integration_trusted_host integration_trusted_host_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.integration_trusted_host
    ADD CONSTRAINT integration_trusted_host_pkey PRIMARY KEY (id);


--
-- Name: jmap_change_log jmap_change_log_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.jmap_change_log
    ADD CONSTRAINT jmap_change_log_pkey PRIMARY KEY (sequence);


--
-- Name: jmap_push_subscription jmap_push_subscription_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.jmap_push_subscription
    ADD CONSTRAINT jmap_push_subscription_pkey PRIMARY KEY (id);


--
-- Name: key_publication key_publication_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.key_publication
    ADD CONSTRAINT key_publication_pkey PRIMARY KEY (id);


--
-- Name: label_binding label_binding_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.label_binding
    ADD CONSTRAINT label_binding_pkey PRIMARY KEY (id);


--
-- Name: label label_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.label
    ADD CONSTRAINT label_pkey PRIMARY KEY (id);


--
-- Name: log_entry log_entry_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.log_entry
    ADD CONSTRAINT log_entry_pkey PRIMARY KEY (id);


--
-- Name: log_settings log_settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.log_settings
    ADD CONSTRAINT log_settings_pkey PRIMARY KEY (id);


--
-- Name: mail_insight mail_insight_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mail_insight
    ADD CONSTRAINT mail_insight_pkey PRIMARY KEY (id);


--
-- Name: mail_provider_config mail_provider_config_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mail_provider_config
    ADD CONSTRAINT mail_provider_config_pkey PRIMARY KEY (id);


--
-- Name: mail_rule mail_rule_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mail_rule
    ADD CONSTRAINT mail_rule_pkey PRIMARY KEY (id);


--
-- Name: mail_template mail_template_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mail_template
    ADD CONSTRAINT mail_template_pkey PRIMARY KEY (id);


--
-- Name: mailbox mailbox_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mailbox
    ADD CONSTRAINT mailbox_pkey PRIMARY KEY (id);


--
-- Name: message_embedding message_embedding_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_embedding
    ADD CONSTRAINT message_embedding_pkey PRIMARY KEY (message_id);


--
-- Name: message_label message_label_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_label
    ADD CONSTRAINT message_label_pkey PRIMARY KEY (message_id, label_id);


--
-- Name: message_location message_location_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_location
    ADD CONSTRAINT message_location_pkey PRIMARY KEY (id);


--
-- Name: message_part message_part_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_part
    ADD CONSTRAINT message_part_pkey PRIMARY KEY (id);


--
-- Name: message message_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message
    ADD CONSTRAINT message_pkey PRIMARY KEY (id);


--
-- Name: message_thread message_thread_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_thread
    ADD CONSTRAINT message_thread_pkey PRIMARY KEY (id);


--
-- Name: message_translation message_translation_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_translation
    ADD CONSTRAINT message_translation_pkey PRIMARY KEY (message_id, target_language);


--
-- Name: messenger_messages messenger_messages_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.messenger_messages
    ADD CONSTRAINT messenger_messages_pkey PRIMARY KEY (id);


--
-- Name: oidc_config oidc_config_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oidc_config
    ADD CONSTRAINT oidc_config_pkey PRIMARY KEY (id);


--
-- Name: pop3_uidl pop3_uidl_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.pop3_uidl
    ADD CONSTRAINT pop3_uidl_pkey PRIMARY KEY (id);


--
-- Name: process_heartbeat process_heartbeat_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.process_heartbeat
    ADD CONSTRAINT process_heartbeat_pkey PRIMARY KEY (id);


--
-- Name: purged_copy purged_copy_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.purged_copy
    ADD CONSTRAINT purged_copy_pkey PRIMARY KEY (id);


--
-- Name: push_delivery push_delivery_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.push_delivery
    ADD CONSTRAINT push_delivery_pkey PRIMARY KEY (id);


--
-- Name: rememberme_token rememberme_token_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rememberme_token
    ADD CONSTRAINT rememberme_token_pkey PRIMARY KEY (series);


--
-- Name: sender_picture sender_picture_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sender_picture
    ADD CONSTRAINT sender_picture_pkey PRIMARY KEY (id);


--
-- Name: sender_picture_settings sender_picture_settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sender_picture_settings
    ADD CONSTRAINT sender_picture_settings_pkey PRIMARY KEY (id);


--
-- Name: smime_certificate smime_certificate_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.smime_certificate
    ADD CONSTRAINT smime_certificate_pkey PRIMARY KEY (id);


--
-- Name: task_alert_delivery task_alert_delivery_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_alert_delivery
    ADD CONSTRAINT task_alert_delivery_pkey PRIMARY KEY (id);


--
-- Name: task_attachment task_attachment_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_attachment
    ADD CONSTRAINT task_attachment_pkey PRIMARY KEY (id);


--
-- Name: task_change_log task_change_log_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_change_log
    ADD CONSTRAINT task_change_log_pkey PRIMARY KEY (sequence);


--
-- Name: task_list task_list_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_list
    ADD CONSTRAINT task_list_pkey PRIMARY KEY (id);


--
-- Name: task task_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task
    ADD CONSTRAINT task_pkey PRIMARY KEY (id);


--
-- Name: template_folder template_folder_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.template_folder
    ADD CONSTRAINT template_folder_pkey PRIMARY KEY (id);


--
-- Name: thread_label thread_label_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.thread_label
    ADD CONSTRAINT thread_label_pkey PRIMARY KEY (message_thread_id, label_id);


--
-- Name: thread_summary thread_summary_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.thread_summary
    ADD CONSTRAINT thread_summary_pkey PRIMARY KEY (thread_id);


--
-- Name: trusted_device trusted_device_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trusted_device
    ADD CONSTRAINT trusted_device_pkey PRIMARY KEY (id);


--
-- Name: trusted_image_sender trusted_image_sender_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trusted_image_sender
    ADD CONSTRAINT trusted_image_sender_pkey PRIMARY KEY (id);


--
-- Name: unified_inbox_account unified_inbox_account_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.unified_inbox_account
    ADD CONSTRAINT unified_inbox_account_pkey PRIMARY KEY (id);


--
-- Name: unified_inbox unified_inbox_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.unified_inbox
    ADD CONSTRAINT unified_inbox_pkey PRIMARY KEY (id);


--
-- Name: update_check update_check_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.update_check
    ADD CONSTRAINT update_check_pkey PRIMARY KEY (id);


--
-- Name: upgrade_task_run upgrade_task_run_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.upgrade_task_run
    ADD CONSTRAINT upgrade_task_run_pkey PRIMARY KEY (id);


--
-- Name: uploaded_blob uploaded_blob_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.uploaded_blob
    ADD CONSTRAINT uploaded_blob_pkey PRIMARY KEY (id);


--
-- Name: user_key_copy user_key_copy_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_key_copy
    ADD CONSTRAINT user_key_copy_pkey PRIMARY KEY (id);


--
-- Name: user_key user_key_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_key
    ADD CONSTRAINT user_key_pkey PRIMARY KEY (id);


--
-- Name: user user_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public."user"
    ADD CONSTRAINT user_pkey PRIMARY KEY (id);


--
-- Name: worker_settings worker_settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.worker_settings
    ADD CONSTRAINT worker_settings_pkey PRIMARY KEY (id);


--
-- Name: idx_1de8fdb866ec35cc; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_1de8fdb866ec35cc ON public.purged_copy USING btree (mailbox_id);


--
-- Name: idx_248992b4537a1329; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_248992b4537a1329 ON public.mail_insight USING btree (message_id);


--
-- Name: idx_248992b49b6b5fba; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_248992b49b6b5fba ON public.mail_insight USING btree (account_id);


--
-- Name: idx_248992b4e2904019; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_248992b4e2904019 ON public.mail_insight USING btree (thread_id);


--
-- Name: idx_24b19c69d3fb; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_24b19c69d3fb ON public.event_suppression USING btree (usr_id);


--
-- Name: idx_4234fd333b92f39; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_4234fd333b92f39 ON public.thread_label USING btree (label_id);


--
-- Name: idx_4234fd38829462f; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_4234fd38829462f ON public.thread_label USING btree (message_thread_id);


--
-- Name: idx_4c62e638c69d3fb; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_4c62e638c69d3fb ON public.contact USING btree (usr_id);


--
-- Name: idx_57b84dda66ec35cc; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_57b84dda66ec35cc ON public.message_location USING btree (mailbox_id);


--
-- Name: idx_57fa09c9a40a2c8; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_57fa09c9a40a2c8 ON public.calendar_event USING btree (calendar_id);


--
-- Name: idx_607d18c9b6b5fba; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_607d18c9b6b5fba ON public.message_thread USING btree (account_id);


--
-- Name: idx_6ea9a1469e82ddea; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_6ea9a1469e82ddea ON public.calendar USING btree (integration_id);


--
-- Name: idx_6ee1527ea40a2c8; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_6ee1527ea40a2c8 ON public.calendar_share_link_calendar USING btree (calendar_id);


--
-- Name: idx_6ee1527eefc8a8ed; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_6ee1527eefc8a8ed ON public.calendar_share_link_calendar USING btree (share_link_id);


--
-- Name: idx_75ea56e0fb7336f0e3bd61ce16ba31dbbf396750; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_75ea56e0fb7336f0e3bd61ce16ba31dbbf396750 ON public.messenger_messages USING btree (queue_name, available_at, delivered_at, id);


--
-- Name: idx_78f8de46e7a1254a; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_78f8de46e7a1254a ON public.contacts_contact_phone USING btree (contact_id);


--
-- Name: idx_7c212a1b9b6b5fba; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_7c212a1b9b6b5fba ON public.email_alias USING btree (account_id);


--
-- Name: idx_7d3656a4c69d3fb; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_7d3656a4c69d3fb ON public.account USING btree (usr_id);


--
-- Name: idx_827b961956f826c4; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_827b961956f826c4 ON public.calendar_booking USING btree (booking_page_id);


--
-- Name: idx_827b9619c69d3fb; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_827b9619c69d3fb ON public.calendar_booking USING btree (usr_id);


--
-- Name: idx_88ed64819b6b5fba; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_88ed64819b6b5fba ON public.uploaded_blob USING btree (account_id);


--
-- Name: idx_90fbf9d3e7a1254a; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_90fbf9d3e7a1254a ON public.contacts_contact_address USING btree (contact_id);


--
-- Name: idx_95d6bb8f537a1329; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_95d6bb8f537a1329 ON public.pop3_uidl USING btree (message_id);


--
-- Name: idx_95d6bb8f9b6b5fba; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_95d6bb8f9b6b5fba ON public.pop3_uidl USING btree (account_id);


--
-- Name: idx_9cafcf7271f7e88b; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_9cafcf7271f7e88b ON public.event_source_link USING btree (event_id);


--
-- Name: idx_9cafcf72dc6b71e0; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_9cafcf72dc6b71e0 ON public.event_source_link USING btree (message_part_id);


--
-- Name: idx_9cf7cbf731b2a36f; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_9cf7cbf731b2a36f ON public.contacts_contact_merge_record USING btree (kept_contact_id);


--
-- Name: idx_9cf7cbf7c69d3fb; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_9cf7cbf7c69d3fb ON public.contacts_contact_merge_record USING btree (usr_id);


--
-- Name: idx_a69fe20b9b6b5fba; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_a69fe20b9b6b5fba ON public.mailbox USING btree (account_id);


--
-- Name: idx_a77cfb6f71f7e88b; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_a77cfb6f71f7e88b ON public.calendar_event_occurrence USING btree (event_id);


--
-- Name: idx_a77cfb6fa40a2c8; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_a77cfb6fa40a2c8 ON public.calendar_event_occurrence USING btree (calendar_id);


--
-- Name: idx_a77cfb6fc69d3fb; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_a77cfb6fc69d3fb ON public.calendar_event_occurrence USING btree (usr_id);


--
-- Name: idx_account_gmail_collected_by; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_account_gmail_collected_by ON public.account USING btree (gmail_collected_by_id);


--
-- Name: idx_address_book_account; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_address_book_account ON public.address_book USING btree (account_id);


--
-- Name: idx_address_book_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_address_book_usr ON public.address_book USING btree (usr_id);


--
-- Name: idx_address_key_binding_email; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_address_key_binding_email ON public.address_key_binding USING btree (email);


--
-- Name: idx_address_key_binding_key; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_address_key_binding_key ON public.address_key_binding USING btree (address_key_id);


--
-- Name: idx_address_key_user_key; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_address_key_user_key ON public.address_key USING btree (user_key_id);


--
-- Name: idx_ai_call_metric_feature_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_ai_call_metric_feature_created ON public.ai_call_metric USING btree (feature, created_at);


--
-- Name: idx_ai_call_metric_model_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_ai_call_metric_model_created ON public.ai_call_metric USING btree (model, created_at);


--
-- Name: idx_api_token_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_api_token_user ON public.api_token USING btree (usr_id);


--
-- Name: idx_b6a973da9e82ddea; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_b6a973da9e82ddea ON public.address_book USING btree (integration_id);


--
-- Name: idx_b6bd307f66ec35cc; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_b6bd307f66ec35cc ON public.message USING btree (mailbox_id);


--
-- Name: idx_b6bd307f9b6b5fba; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_b6bd307f9b6b5fba ON public.message USING btree (account_id);


--
-- Name: idx_b6bd307fe2904019; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_b6bd307fe2904019 ON public.message USING btree (thread_id);


--
-- Name: idx_backfill_run_task_name_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_backfill_run_task_name_id ON public.backfill_run USING btree (task_name, id);


--
-- Name: idx_background_job_owner_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_background_job_owner_state ON public.background_job USING btree (usr_id, state);


--
-- Name: idx_booking_page_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_booking_page_usr ON public.booking_page USING btree (usr_id);


--
-- Name: idx_c6caea654d474419; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_c6caea654d474419 ON public.contacts_contact USING btree (address_book_id);


--
-- Name: idx_c6caea65c69d3fb; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_c6caea65c69d3fb ON public.contacts_contact USING btree (usr_id);


--
-- Name: idx_c72b91c59b6b5fba; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_c72b91c59b6b5fba ON public.gmail_skipped_message USING btree (account_id);


--
-- Name: idx_c9b946ea40a2c8; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_c9b946ea40a2c8 ON public.booking_page USING btree (calendar_id);


--
-- Name: idx_calendar_account; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_account ON public.calendar USING btree (account_id);


--
-- Name: idx_calendar_alert_delivery_trigger; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_alert_delivery_trigger ON public.calendar_alert_delivery USING btree (trigger_at);


--
-- Name: idx_calendar_booking_usr_starts; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_booking_usr_starts ON public.calendar_booking USING btree (usr_id, starts_at);


--
-- Name: idx_calendar_change_log_calendar_sequence; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_change_log_calendar_sequence ON public.calendar_change_log USING btree (calendar_id, sequence);


--
-- Name: idx_calendar_change_log_user_sequence; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_change_log_user_sequence ON public.calendar_change_log USING btree (user_id, sequence);


--
-- Name: idx_calendar_event_calendar_starts; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_event_calendar_starts ON public.calendar_event USING btree (calendar_id, starts_at);


--
-- Name: idx_calendar_event_calendar_sync_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_event_calendar_sync_state ON public.calendar_event USING btree (calendar_id, sync_state);


--
-- Name: idx_calendar_event_kind; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_event_kind ON public.calendar_event USING btree (kind);


--
-- Name: idx_calendar_event_remote; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_event_remote ON public.calendar_event USING hash (remote_id);


--
-- Name: idx_calendar_event_remote_instances; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_event_remote_instances ON public.calendar_event USING gin (remote_instances);


--
-- Name: idx_calendar_event_uid; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_event_uid ON public.calendar_event USING hash (uid);


--
-- Name: idx_calendar_event_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_event_usr ON public.calendar_event USING btree (usr_id);


--
-- Name: idx_calendar_push_channel; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_push_channel ON public.calendar USING hash (push_channel_id);


--
-- Name: idx_calendar_share_link_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_share_link_usr ON public.calendar_share_link USING btree (usr_id);


--
-- Name: idx_calendar_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_calendar_usr ON public.calendar USING btree (usr_id);


--
-- Name: idx_category_report_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_category_report_created ON public.category_report USING btree (created_at);


--
-- Name: idx_category_report_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_category_report_usr ON public.category_report USING btree (usr_id);


--
-- Name: idx_ceo_calendar_starts; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_ceo_calendar_starts ON public.calendar_event_occurrence USING btree (calendar_id, starts_at);


--
-- Name: idx_ceo_span; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_ceo_span ON public.calendar_event_occurrence USING gist (calendar_id, span);


--
-- Name: idx_ceo_starts; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_ceo_starts ON public.calendar_event_occurrence USING btree (starts_at);


--
-- Name: idx_ceo_usr_starts; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_ceo_usr_starts ON public.calendar_event_occurrence USING btree (usr_id, starts_at);


--
-- Name: idx_client_error_last_seen; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_client_error_last_seen ON public.client_error USING btree (last_seen_at);


--
-- Name: idx_contact_change_log_user_sequence; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_contact_change_log_user_sequence ON public.contact_change_log USING btree (user_id, sequence);


--
-- Name: idx_contacts_contact_book_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_contacts_contact_book_state ON public.contacts_contact USING btree (address_book_id, sync_state);


--
-- Name: idx_contacts_contact_owner_updated; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_contacts_contact_owner_updated ON public.contacts_contact USING btree (usr_id, updated_at);


--
-- Name: idx_contacts_merge_owner_undo; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_contacts_merge_owner_undo ON public.contacts_contact_merge_record USING btree (usr_id, undo_until);


--
-- Name: idx_d01abe64c69d3fb; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_d01abe64c69d3fb ON public.background_job USING btree (usr_id);


--
-- Name: idx_d291d89bc69d3fb; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_d291d89bc69d3fb ON public.trusted_image_sender USING btree (usr_id);


--
-- Name: idx_db2535efe7a1254a; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_db2535efe7a1254a ON public.contacts_contact_email USING btree (contact_id);


--
-- Name: idx_dd074a4b4da1e751; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_dd074a4b4da1e751 ON public.backfill_run USING btree (requested_by_id);


--
-- Name: idx_demo_visit_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_demo_visit_created_at ON public.demo_visit USING btree (created_at);


--
-- Name: idx_e09aeb1f537a1329; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_e09aeb1f537a1329 ON public.message_part USING btree (message_id);


--
-- Name: idx_e50fe6a656f826c4; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_e50fe6a656f826c4 ON public.booking_page_calendar USING btree (booking_page_id);


--
-- Name: idx_e50fe6a6a40a2c8; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_e50fe6a6a40a2c8 ON public.booking_page_calendar USING btree (calendar_id);


--
-- Name: idx_e771c2076d6c2dfa; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_e771c2076d6c2dfa ON public.contacts_contact_relation USING btree (related_contact_id);


--
-- Name: idx_e771c207b5cbbc0f; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_e771c207b5cbbc0f ON public.contacts_contact_relation USING btree (owner_contact_id);


--
-- Name: idx_ea750e8727aca70; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_ea750e8727aca70 ON public.label USING btree (parent_id);


--
-- Name: idx_eba33fa59b6b5fba; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_eba33fa59b6b5fba ON public.mail_rule USING btree (account_id);


--
-- Name: idx_efd79e0c33b92f39; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_efd79e0c33b92f39 ON public.label_binding USING btree (label_id);


--
-- Name: idx_email_alias_address; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_email_alias_address ON public.email_alias USING btree (address);


--
-- Name: idx_event_source_link_dedup; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_event_source_link_dedup ON public.event_source_link USING hash (dedup_key);


--
-- Name: idx_event_source_link_message; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_event_source_link_message ON public.event_source_link USING btree (message_id);


--
-- Name: idx_f101af0333b92f39; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_f101af0333b92f39 ON public.message_label USING btree (label_id);


--
-- Name: idx_f101af03537a1329; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_f101af03537a1329 ON public.message_label USING btree (message_id);


--
-- Name: idx_f9097da2537a1329; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_f9097da2537a1329 ON public.event_proposal USING btree (message_id);


--
-- Name: idx_f9097da2c69d3fb; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_f9097da2c69d3fb ON public.event_proposal USING btree (usr_id);


--
-- Name: idx_inbox_category_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_inbox_category_usr ON public.inbox_category USING btree (usr_id);


--
-- Name: idx_insight_report_account; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_insight_report_account ON public.insight_report USING btree (account_id);


--
-- Name: idx_insight_report_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_insight_report_created_at ON public.insight_report USING btree (created_at);


--
-- Name: idx_insight_report_handled_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_insight_report_handled_at ON public.insight_report USING btree (handled_at);


--
-- Name: idx_insight_report_message; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_insight_report_message ON public.insight_report USING btree (message_id);


--
-- Name: idx_insight_report_reported_by; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_insight_report_reported_by ON public.insight_report USING btree (reported_by_id);


--
-- Name: idx_integration_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_integration_user ON public.integration USING btree (usr_id);


--
-- Name: idx_jmap_change_scan; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_jmap_change_scan ON public.jmap_change_log USING btree (account_id, object_type, sequence);


--
-- Name: idx_key_publication_address_key; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_key_publication_address_key ON public.key_publication USING btree (address_key_id);


--
-- Name: idx_label_binding_account; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_label_binding_account ON public.label_binding USING btree (account_id);


--
-- Name: idx_label_binding_gmail_label_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_label_binding_gmail_label_id ON public.label_binding USING btree (gmail_label_id);


--
-- Name: idx_label_binding_graph_category_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_label_binding_graph_category_id ON public.label_binding USING btree (graph_category_id);


--
-- Name: idx_label_binding_graph_folder_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_label_binding_graph_folder_id ON public.label_binding USING btree (graph_folder_id);


--
-- Name: idx_label_binding_jmap_mailbox_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_label_binding_jmap_mailbox_id ON public.label_binding USING btree (jmap_mailbox_id);


--
-- Name: idx_label_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_label_usr ON public.label USING btree (usr_id);


--
-- Name: idx_log_entry_channel; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_log_entry_channel ON public.log_entry USING btree (channel);


--
-- Name: idx_log_entry_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_log_entry_created_at ON public.log_entry USING btree (created_at);


--
-- Name: idx_log_entry_level; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_log_entry_level ON public.log_entry USING btree (level);


--
-- Name: idx_mail_insight_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_mail_insight_created_at ON public.mail_insight USING btree (created_at);


--
-- Name: idx_mail_insight_happens_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_mail_insight_happens_at ON public.mail_insight USING btree (happens_at);


--
-- Name: idx_mail_rule_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_mail_rule_usr ON public.mail_rule USING btree (usr_id);


--
-- Name: idx_mail_template_account; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_mail_template_account ON public.mail_template USING btree (account_id);


--
-- Name: idx_mail_template_folder; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_mail_template_folder ON public.mail_template USING btree (folder_id);


--
-- Name: idx_mail_template_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_mail_template_usr ON public.mail_template USING btree (usr_id);


--
-- Name: idx_message_account_accepted_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_account_accepted_at ON public.message USING btree (account_id, provider_accepted_at);


--
-- Name: idx_message_account_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_account_created_at ON public.message USING btree (account_id, created_at);


--
-- Name: idx_message_account_received_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_account_received_at ON public.message USING btree (account_id, received_at DESC NULLS LAST, id DESC);


--
-- Name: idx_message_ai_categorised; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_ai_categorised ON public.message USING btree (ai_categorised_at) WHERE (ai_categorised_at IS NOT NULL);


--
-- Name: idx_message_body_html_text_trgm; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_body_html_text_trgm ON public.message USING gin (body_html_text public.gin_trgm_ops);


--
-- Name: idx_message_body_text_trgm; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_body_text_trgm ON public.message USING gin (body_text public.gin_trgm_ops);


--
-- Name: idx_message_category_held; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_category_held ON public.message USING btree (category_held_at) WHERE (category_held_at IS NOT NULL);


--
-- Name: idx_message_embedding_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_embedding_created ON public.message_embedding USING btree (created_at);


--
-- Name: idx_message_embedding_model; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_embedding_model ON public.message_embedding USING btree (model, dimensions);


--
-- Name: idx_message_epoch_ghost; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_epoch_ghost ON public.message USING btree (id) WHERE (received_at < '1971-01-01 00:00:00'::timestamp without time zone);


--
-- Name: idx_message_flags_touched_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_flags_touched_at ON public.message USING btree (flags_touched_at) WHERE (flags_touched_at IS NOT NULL);


--
-- Name: idx_message_from_address_trgm; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_from_address_trgm ON public.message USING gin (from_address public.gin_trgm_ops);


--
-- Name: idx_message_from_name_trgm; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_from_name_trgm ON public.message USING gin (from_name public.gin_trgm_ops);


--
-- Name: idx_message_gmail_carrier_account; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_gmail_carrier_account ON public.message USING btree (gmail_carrier_account_id);


--
-- Name: idx_message_labels_touched_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_labels_touched_at ON public.message USING btree (labels_touched_at) WHERE (labels_touched_at IS NOT NULL);


--
-- Name: idx_message_location_message; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_location_message ON public.message_location USING btree (message_id);


--
-- Name: idx_message_message_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_message_id ON public.message USING btree (message_id);


--
-- Name: idx_message_pinned; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_pinned ON public.message USING btree (thread_id) WHERE (pinned_at IS NOT NULL);


--
-- Name: idx_message_provider_thread_key_account; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_provider_thread_key_account ON public.message USING btree (provider_thread_key, account_id);


--
-- Name: idx_message_referenced_ids; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_referenced_ids ON public.message USING gin (((COALESCE((in_reply_to)::jsonb, '[]'::jsonb) || COALESCE((thread_references)::jsonb, '[]'::jsonb))) jsonb_path_ops);


--
-- Name: idx_message_rule_builtin_rule; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_rule_builtin_rule ON public.message USING btree (rule_builtin_rule_id) WHERE (rule_builtin_rule_id IS NOT NULL);


--
-- Name: idx_message_rule_category; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_rule_category ON public.message USING btree (rule_category_id) WHERE (rule_category_id IS NOT NULL);


--
-- Name: idx_message_search_vector; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_search_vector ON public.message USING gin (search_vector);


--
-- Name: idx_message_search_vector_pending; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_search_vector_pending ON public.message USING btree (id) WHERE (search_vector IS NULL);


--
-- Name: idx_message_send_failed; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_send_failed ON public.message USING btree (account_id) WHERE (send_failed_at IS NOT NULL);


--
-- Name: idx_message_server_email_id_account; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_server_email_id_account ON public.message USING btree (server_email_id, account_id) WHERE (server_email_id IS NOT NULL);


--
-- Name: idx_message_snoozed_until; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_snoozed_until ON public.message USING btree (snoozed_until) WHERE (snoozed_until IS NOT NULL);


--
-- Name: idx_message_subject_trgm; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_subject_trgm ON public.message USING gin (subject public.gin_trgm_ops);


--
-- Name: idx_message_thread_account_last_message; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_thread_account_last_message ON public.message_thread USING btree (account_id, last_message_at DESC, id DESC);


--
-- Name: idx_message_thread_account_normalized_subject; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_thread_account_normalized_subject ON public.message_thread USING btree (account_id, normalized_subject);


--
-- Name: idx_message_thread_account_pinned; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_thread_account_pinned ON public.message_thread USING btree (account_id) WHERE (pinned_at IS NOT NULL);


--
-- Name: idx_message_thread_account_starred; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_thread_account_starred ON public.message_thread USING btree (account_id) WHERE (starred_at IS NOT NULL);


--
-- Name: idx_message_thread_account_unread; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_thread_account_unread ON public.message_thread USING btree (account_id) WHERE (unread_count > 0);


--
-- Name: idx_message_thread_snoozed_until; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_thread_snoozed_until ON public.message_thread USING btree (snoozed_until) WHERE (snoozed_until IS NOT NULL);


--
-- Name: idx_message_thread_user_category; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_thread_user_category ON public.message_thread USING btree (user_category_id) WHERE (user_category_id IS NOT NULL);


--
-- Name: idx_message_unseen_mailbox; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_unseen_mailbox ON public.message USING btree (mailbox_id) WHERE (seen_at IS NULL);


--
-- Name: idx_message_vanished; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_message_vanished ON public.message USING btree (account_id, vanished_at);


--
-- Name: idx_purged_copy_message_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_purged_copy_message_id ON public.purged_copy USING btree (message_id);


--
-- Name: idx_push_delivery_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_push_delivery_created_at ON public.push_delivery USING btree (created_at);


--
-- Name: idx_push_delivery_device; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_push_delivery_device ON public.push_delivery USING btree (usr_id, device_client_id, created_at);


--
-- Name: idx_push_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_push_user ON public.jmap_push_subscription USING btree (usr_id);


--
-- Name: idx_sender_picture_last_seen_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sender_picture_last_seen_at ON public.sender_picture USING btree (last_seen_at);


--
-- Name: idx_smime_certificate_user_key; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_smime_certificate_user_key ON public.smime_certificate USING btree (user_key_id);


--
-- Name: idx_task_alert_delivery_reminder; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_alert_delivery_reminder ON public.task_alert_delivery USING btree (reminder_at);


--
-- Name: idx_task_alert_delivery_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_alert_delivery_usr ON public.task_alert_delivery USING btree (usr_id);


--
-- Name: idx_task_attachment_task; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_attachment_task ON public.task_attachment USING btree (task_id);


--
-- Name: idx_task_attachment_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_attachment_usr ON public.task_attachment USING btree (usr_id);


--
-- Name: idx_task_change_log_user_sequence; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_change_log_user_sequence ON public.task_change_log USING btree (user_id, sequence);


--
-- Name: idx_task_list_account; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_list_account ON public.task_list USING btree (account_id);


--
-- Name: idx_task_list_integration; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_list_integration ON public.task_list USING btree (integration_id);


--
-- Name: idx_task_list_parent; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_list_parent ON public.task USING btree (task_list_id, parent_id);


--
-- Name: idx_task_list_remote; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_list_remote ON public.task USING btree (task_list_id, remote_id_hash);


--
-- Name: idx_task_list_sync_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_list_sync_state ON public.task USING btree (task_list_id, sync_state);


--
-- Name: idx_task_list_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_list_usr ON public.task_list USING btree (usr_id);


--
-- Name: idx_task_occurrence_of; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_occurrence_of ON public.task USING btree (occurrence_of_id);


--
-- Name: idx_task_parent; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_parent ON public.task USING btree (parent_id);


--
-- Name: idx_task_usr_due; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_usr_due ON public.task USING btree (usr_id, due_date, due_at);


--
-- Name: idx_template_folder_account; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_template_folder_account ON public.template_folder USING btree (account_id);


--
-- Name: idx_template_folder_parent; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_template_folder_parent ON public.template_folder USING btree (parent_id);


--
-- Name: idx_template_folder_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_template_folder_usr ON public.template_folder USING btree (usr_id);


--
-- Name: idx_thread_summary_model; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_thread_summary_model ON public.thread_summary USING btree (model, prompt_hash);


--
-- Name: idx_trusted_device_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_trusted_device_user ON public.trusted_device USING btree (usr_id);


--
-- Name: idx_unified_inbox_account_account; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_unified_inbox_account_account ON public.unified_inbox_account USING btree (account_id);


--
-- Name: idx_unified_inbox_account_inbox; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_unified_inbox_account_inbox ON public.unified_inbox_account USING btree (inbox_id);


--
-- Name: idx_unified_inbox_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_unified_inbox_usr ON public.unified_inbox USING btree (usr_id);


--
-- Name: idx_uploaded_blob_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_uploaded_blob_created ON public.uploaded_blob USING btree (created_at);


--
-- Name: idx_user_key_copy_key; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_user_key_copy_key ON public.user_key_copy USING btree (user_key_id);


--
-- Name: idx_user_key_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_user_key_user ON public.user_key USING btree (usr_id);


--
-- Name: uniq_8d93d649e7927c74; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_8d93d649e7927c74 ON public."user" USING btree (email);


--
-- Name: uniq_address_book_account_remote; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_address_book_account_remote ON public.address_book USING btree (account_id, remote_id);


--
-- Name: uniq_address_book_integration_remote; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_address_book_integration_remote ON public.address_book USING btree (integration_id, remote_id);


--
-- Name: uniq_address_key_binding; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_address_key_binding ON public.address_key_binding USING btree (address_key_id, email);


--
-- Name: uniq_address_key_fingerprint; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_address_key_fingerprint ON public.address_key USING btree (usr_id, fingerprint);


--
-- Name: uniq_ai_backfill_state_singleton; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_ai_backfill_state_singleton ON public.ai_backfill_state USING btree (singleton);


--
-- Name: uniq_ai_settings_singleton; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_ai_settings_singleton ON public.ai_settings USING btree (singleton);


--
-- Name: uniq_api_token_hash; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_api_token_hash ON public.api_token USING btree (token_hash);


--
-- Name: uniq_booking_page_token_digest; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_booking_page_token_digest ON public.booking_page USING btree (token_digest);


--
-- Name: uniq_calendar_account_remote; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_calendar_account_remote ON public.calendar USING btree (account_id, remote_id_hash);


--
-- Name: uniq_calendar_alert_delivery_event_alert_instance; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_calendar_alert_delivery_event_alert_instance ON public.calendar_alert_delivery USING btree (event_id, alert_key, recurrence_id);


--
-- Name: uniq_calendar_booking_event; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_calendar_booking_event ON public.calendar_booking USING btree (event_id);


--
-- Name: uniq_calendar_booking_page_start; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_calendar_booking_page_start ON public.calendar_booking USING btree (booking_page_id, starts_at);


--
-- Name: uniq_calendar_event_calendar_uid; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_calendar_event_calendar_uid ON public.calendar_event USING btree (calendar_id, uid_hash);


--
-- Name: uniq_calendar_integration_remote; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_calendar_integration_remote ON public.calendar USING btree (integration_id, remote_id_hash);


--
-- Name: uniq_calendar_push_channel_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_calendar_push_channel_id ON public.calendar USING btree (push_channel_id_hash);


--
-- Name: uniq_calendar_share_link_token_digest; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_calendar_share_link_token_digest ON public.calendar_share_link USING btree (token_digest);


--
-- Name: uniq_ceo_event_recurrence; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_ceo_event_recurrence ON public.calendar_event_occurrence USING btree (event_id, recurrence_id);


--
-- Name: uniq_client_error_fingerprint; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_client_error_fingerprint ON public.client_error USING btree (fingerprint);


--
-- Name: uniq_contact_certificate_address_fingerprint; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_contact_certificate_address_fingerprint ON public.contact_certificate USING btree (usr_id, email, fingerprint);


--
-- Name: uniq_contact_certificate_current; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_contact_certificate_current ON public.contact_certificate USING btree (usr_id, email) WHERE ((status)::text = 'current'::text);


--
-- Name: uniq_contact_key_address_fingerprint; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_contact_key_address_fingerprint ON public.contact_key USING btree (usr_id, email, fingerprint);


--
-- Name: uniq_contact_key_current; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_contact_key_current ON public.contact_key USING btree (usr_id, email) WHERE ((status)::text = 'current'::text);


--
-- Name: uniq_contact_user_email; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_contact_user_email ON public.contact USING btree (usr_id, email);


--
-- Name: uniq_contacts_contact_book_uid; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_contacts_contact_book_uid ON public.contacts_contact USING btree (address_book_id, uid);


--
-- Name: uniq_contacts_email_contact_email; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_contacts_email_contact_email ON public.contacts_contact_email USING btree (contact_id, email);


--
-- Name: uniq_contacts_phone_contact_phone; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_contacts_phone_contact_phone ON public.contacts_contact_phone USING btree (contact_id, phone);


--
-- Name: uniq_contacts_relation_triple; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_contacts_relation_triple ON public.contacts_contact_relation USING btree (owner_contact_id, related_contact_id, rel_type);


--
-- Name: uniq_efd79e0c66ec35cc; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_efd79e0c66ec35cc ON public.label_binding USING btree (mailbox_id);


--
-- Name: uniq_email_alias_account_address; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_email_alias_account_address ON public.email_alias USING btree (account_id, address);


--
-- Name: uniq_event_proposal_message_starts_at; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_event_proposal_message_starts_at ON public.event_proposal USING btree (message_id, starts_at);


--
-- Name: uniq_event_source_link; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_event_source_link ON public.event_source_link USING btree (event_id, message_id, extractor);


--
-- Name: uniq_event_suppression; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_event_suppression ON public.event_suppression USING btree (usr_id, dedup_key_hash);


--
-- Name: uniq_fcm_config_singleton; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_fcm_config_singleton ON public.fcm_config USING btree (singleton);


--
-- Name: uniq_gmail_skipped_message; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_gmail_skipped_message ON public.gmail_skipped_message USING btree (account_id, gmail_id);


--
-- Name: uniq_heartbeat_type_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_heartbeat_type_key ON public.process_heartbeat USING btree (type, beat_key);


--
-- Name: uniq_integration_provider_config_provider; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_integration_provider_config_provider ON public.integration_provider_config USING btree (provider);


--
-- Name: uniq_integration_trusted_host_host; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_integration_trusted_host_host ON public.integration_trusted_host USING btree (host);


--
-- Name: uniq_integration_user_provider_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_integration_user_provider_name ON public.integration USING btree (usr_id, provider, name);


--
-- Name: uniq_key_publication; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_key_publication ON public.key_publication USING btree (address_key_id, host, email);


--
-- Name: uniq_label_binding_label_account; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_label_binding_label_account ON public.label_binding USING btree (label_id, account_id);


--
-- Name: uniq_log_settings_singleton; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_log_settings_singleton ON public.log_settings USING btree (singleton);


--
-- Name: uniq_mail_insight_account_dedupe; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_mail_insight_account_dedupe ON public.mail_insight USING btree (account_id, dedupe_key);


--
-- Name: uniq_mail_provider_config_provider; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_mail_provider_config_provider ON public.mail_provider_config USING btree (provider);


--
-- Name: uniq_message_gmail_id_account; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_message_gmail_id_account ON public.message USING btree (gmail_id, account_id);


--
-- Name: uniq_message_graph_id_account; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_message_graph_id_account ON public.message USING btree (graph_id, account_id);


--
-- Name: uniq_message_jmap_id_account; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_message_jmap_id_account ON public.message USING btree (jmap_id, account_id);


--
-- Name: uniq_message_location_mailbox_imap_uid; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_message_location_mailbox_imap_uid ON public.message_location USING btree (mailbox_id, imap_uid);


--
-- Name: uniq_message_mailbox_imap_uid; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_message_mailbox_imap_uid ON public.message USING btree (mailbox_id, imap_uid);


--
-- Name: uniq_message_thread_provider_key_account; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_message_thread_provider_key_account ON public.message_thread USING btree (provider_thread_key, account_id);


--
-- Name: uniq_oidc_config_singleton; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_oidc_config_singleton ON public.oidc_config USING btree (singleton);


--
-- Name: uniq_pop3_uidl_account_uidl; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_pop3_uidl_account_uidl ON public.pop3_uidl USING btree (account_id, uidl);


--
-- Name: uniq_purged_copy_mailbox_imap_uid; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_purged_copy_mailbox_imap_uid ON public.purged_copy USING btree (mailbox_id, imap_uid);


--
-- Name: uniq_push_device; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_push_device ON public.jmap_push_subscription USING btree (usr_id, device_client_id);


--
-- Name: uniq_sender_picture_kind_subject; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_sender_picture_kind_subject ON public.sender_picture USING btree (kind, subject);


--
-- Name: uniq_sender_picture_settings_singleton; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_sender_picture_settings_singleton ON public.sender_picture_settings USING btree (singleton);


--
-- Name: uniq_smime_certificate_fingerprint; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_smime_certificate_fingerprint ON public.smime_certificate USING btree (usr_id, fingerprint);


--
-- Name: uniq_task_alert_delivery_task_reminder; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_task_alert_delivery_task_reminder ON public.task_alert_delivery USING btree (task_id, reminder_at);


--
-- Name: uniq_task_list_account_remote; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_task_list_account_remote ON public.task_list USING btree (account_id, remote_id_hash);


--
-- Name: uniq_task_list_default_usr; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_task_list_default_usr ON public.task_list USING btree (usr_id) WHERE (is_default = true);


--
-- Name: uniq_task_list_integration_remote; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_task_list_integration_remote ON public.task_list USING btree (integration_id, remote_id_hash);


--
-- Name: uniq_task_list_uid; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_task_list_uid ON public.task USING btree (task_list_id, uid_hash);


--
-- Name: uniq_trusted_device_hash; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_trusted_device_hash ON public.trusted_device USING btree (token_hash);


--
-- Name: uniq_trusted_image_sender; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_trusted_image_sender ON public.trusted_image_sender USING btree (usr_id, address);


--
-- Name: uniq_unified_inbox_account_pair; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_unified_inbox_account_pair ON public.unified_inbox_account USING btree (inbox_id, account_id);


--
-- Name: uniq_unified_inbox_other; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_unified_inbox_other ON public.unified_inbox USING btree (usr_id) WHERE (is_other = true);


--
-- Name: uniq_update_check_singleton; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_update_check_singleton ON public.update_check USING btree (singleton);


--
-- Name: uniq_upgrade_task_run_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_upgrade_task_run_name ON public.upgrade_task_run USING btree (name);


--
-- Name: uniq_user_oidc_identity; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_user_oidc_identity ON public."user" USING btree (oidc_issuer, oidc_subject);


--
-- Name: uniq_worker_settings_singleton; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uniq_worker_settings_singleton ON public.worker_settings USING btree (singleton);


--
-- Name: jmap_change_log jmap_change_log_sequence; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER jmap_change_log_sequence BEFORE INSERT ON public.jmap_change_log FOR EACH ROW EXECUTE FUNCTION public.plmail_jmap_change_log_sequence();


--
-- Name: message message_binned_delete; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER message_binned_delete AFTER DELETE ON public.message REFERENCING OLD TABLE AS gone FOR EACH STATEMENT EXECUTE FUNCTION public.plmail_message_binned_deleted();


--
-- Name: message message_binned_insert; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER message_binned_insert AFTER INSERT ON public.message FOR EACH ROW WHEN ((new.thread_id IS NOT NULL)) EXECUTE FUNCTION public.plmail_message_binned();


--
-- Name: message message_binned_move; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER message_binned_move AFTER UPDATE OF thread_id ON public.message FOR EACH ROW WHEN ((old.thread_id IS DISTINCT FROM new.thread_id)) EXECUTE FUNCTION public.plmail_message_binned();


--
-- Name: message_label message_label_binned_delete; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER message_label_binned_delete AFTER DELETE ON public.message_label REFERENCING OLD TABLE AS changed FOR EACH STATEMENT EXECUTE FUNCTION public.plmail_message_label_binned();


--
-- Name: message_label message_label_binned_insert; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER message_label_binned_insert AFTER INSERT ON public.message_label REFERENCING NEW TABLE AS changed FOR EACH STATEMENT EXECUTE FUNCTION public.plmail_message_label_binned();


--
-- Name: thread_label thread_label_binned_delete; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER thread_label_binned_delete AFTER DELETE ON public.thread_label REFERENCING OLD TABLE AS changed FOR EACH STATEMENT EXECUTE FUNCTION public.plmail_thread_label_binned();


--
-- Name: thread_label thread_label_binned_insert; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER thread_label_binned_insert AFTER INSERT ON public.thread_label REFERENCING NEW TABLE AS changed FOR EACH STATEMENT EXECUTE FUNCTION public.plmail_thread_label_binned();


--
-- Name: message trg_message_search_vector; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_message_search_vector BEFORE INSERT OR UPDATE OF subject, from_name, from_address, body_text, body_html_text, search_vector ON public.message FOR EACH ROW EXECUTE FUNCTION public.plmail_message_search_vector();


--
-- Name: calendar_share_link fk_1d21506dc69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_share_link
    ADD CONSTRAINT fk_1d21506dc69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: purged_copy fk_1de8fdb866ec35cc; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.purged_copy
    ADD CONSTRAINT fk_1de8fdb866ec35cc FOREIGN KEY (mailbox_id) REFERENCES public.mailbox(id) ON DELETE CASCADE;


--
-- Name: unified_inbox_account fk_218e3a5518da89dd; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.unified_inbox_account
    ADD CONSTRAINT fk_218e3a5518da89dd FOREIGN KEY (inbox_id) REFERENCES public.unified_inbox(id) ON DELETE CASCADE;


--
-- Name: unified_inbox_account fk_218e3a559b6b5fba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.unified_inbox_account
    ADD CONSTRAINT fk_218e3a559b6b5fba FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: mail_insight fk_248992b4537a1329; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mail_insight
    ADD CONSTRAINT fk_248992b4537a1329 FOREIGN KEY (message_id) REFERENCES public.message(id) ON DELETE SET NULL;


--
-- Name: mail_insight fk_248992b49b6b5fba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mail_insight
    ADD CONSTRAINT fk_248992b49b6b5fba FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: mail_insight fk_248992b4e2904019; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mail_insight
    ADD CONSTRAINT fk_248992b4e2904019 FOREIGN KEY (thread_id) REFERENCES public.message_thread(id) ON DELETE SET NULL;


--
-- Name: event_suppression fk_24b19c69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.event_suppression
    ADD CONSTRAINT fk_24b19c69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: thread_label fk_4234fd333b92f39; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.thread_label
    ADD CONSTRAINT fk_4234fd333b92f39 FOREIGN KEY (label_id) REFERENCES public.label(id) ON DELETE CASCADE;


--
-- Name: thread_label fk_4234fd38829462f; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.thread_label
    ADD CONSTRAINT fk_4234fd38829462f FOREIGN KEY (message_thread_id) REFERENCES public.message_thread(id) ON DELETE CASCADE;


--
-- Name: contact fk_4c62e638c69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contact
    ADD CONSTRAINT fk_4c62e638c69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: message_location fk_57b84dda537a1329; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_location
    ADD CONSTRAINT fk_57b84dda537a1329 FOREIGN KEY (message_id) REFERENCES public.message(id) ON DELETE CASCADE;


--
-- Name: message_location fk_57b84dda66ec35cc; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_location
    ADD CONSTRAINT fk_57b84dda66ec35cc FOREIGN KEY (mailbox_id) REFERENCES public.mailbox(id) ON DELETE CASCADE;


--
-- Name: calendar_event fk_57fa09c9a40a2c8; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_event
    ADD CONSTRAINT fk_57fa09c9a40a2c8 FOREIGN KEY (calendar_id) REFERENCES public.calendar(id) ON DELETE CASCADE;


--
-- Name: calendar_event fk_57fa09c9c69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_event
    ADD CONSTRAINT fk_57fa09c9c69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: message_thread fk_607d18c9b6b5fba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_thread
    ADD CONSTRAINT fk_607d18c9b6b5fba FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: calendar fk_6ea9a1469b6b5fba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar
    ADD CONSTRAINT fk_6ea9a1469b6b5fba FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: calendar fk_6ea9a1469e82ddea; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar
    ADD CONSTRAINT fk_6ea9a1469e82ddea FOREIGN KEY (integration_id) REFERENCES public.integration(id) ON DELETE CASCADE;


--
-- Name: calendar fk_6ea9a146c69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar
    ADD CONSTRAINT fk_6ea9a146c69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: calendar_share_link_calendar fk_6ee1527ea40a2c8; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_share_link_calendar
    ADD CONSTRAINT fk_6ee1527ea40a2c8 FOREIGN KEY (calendar_id) REFERENCES public.calendar(id) ON DELETE CASCADE;


--
-- Name: calendar_share_link_calendar fk_6ee1527eefc8a8ed; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_share_link_calendar
    ADD CONSTRAINT fk_6ee1527eefc8a8ed FOREIGN KEY (share_link_id) REFERENCES public.calendar_share_link(id) ON DELETE CASCADE;


--
-- Name: contacts_contact_phone fk_78f8de46e7a1254a; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact_phone
    ADD CONSTRAINT fk_78f8de46e7a1254a FOREIGN KEY (contact_id) REFERENCES public.contacts_contact(id) ON DELETE CASCADE;


--
-- Name: jmap_push_subscription fk_79282a2dc69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.jmap_push_subscription
    ADD CONSTRAINT fk_79282a2dc69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: api_token fk_7ba2f5ebc69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.api_token
    ADD CONSTRAINT fk_7ba2f5ebc69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: email_alias fk_7c212a1b9b6b5fba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.email_alias
    ADD CONSTRAINT fk_7c212a1b9b6b5fba FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: account fk_7d3656a4c69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account
    ADD CONSTRAINT fk_7d3656a4c69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id);


--
-- Name: calendar_booking fk_827b961956f826c4; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_booking
    ADD CONSTRAINT fk_827b961956f826c4 FOREIGN KEY (booking_page_id) REFERENCES public.booking_page(id) ON DELETE CASCADE;


--
-- Name: calendar_booking fk_827b961971f7e88b; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_booking
    ADD CONSTRAINT fk_827b961971f7e88b FOREIGN KEY (event_id) REFERENCES public.calendar_event(id) ON DELETE CASCADE;


--
-- Name: calendar_booking fk_827b9619c69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_booking
    ADD CONSTRAINT fk_827b9619c69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: uploaded_blob fk_88ed64819b6b5fba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.uploaded_blob
    ADD CONSTRAINT fk_88ed64819b6b5fba FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: contacts_contact_address fk_90fbf9d3e7a1254a; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact_address
    ADD CONSTRAINT fk_90fbf9d3e7a1254a FOREIGN KEY (contact_id) REFERENCES public.contacts_contact(id) ON DELETE CASCADE;


--
-- Name: pop3_uidl fk_95d6bb8f537a1329; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.pop3_uidl
    ADD CONSTRAINT fk_95d6bb8f537a1329 FOREIGN KEY (message_id) REFERENCES public.message(id) ON DELETE SET NULL;


--
-- Name: pop3_uidl fk_95d6bb8f9b6b5fba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.pop3_uidl
    ADD CONSTRAINT fk_95d6bb8f9b6b5fba FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: event_source_link fk_9cafcf72537a1329; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.event_source_link
    ADD CONSTRAINT fk_9cafcf72537a1329 FOREIGN KEY (message_id) REFERENCES public.message(id) ON DELETE CASCADE;


--
-- Name: event_source_link fk_9cafcf7271f7e88b; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.event_source_link
    ADD CONSTRAINT fk_9cafcf7271f7e88b FOREIGN KEY (event_id) REFERENCES public.calendar_event(id) ON DELETE CASCADE;


--
-- Name: event_source_link fk_9cafcf72dc6b71e0; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.event_source_link
    ADD CONSTRAINT fk_9cafcf72dc6b71e0 FOREIGN KEY (message_part_id) REFERENCES public.message_part(id) ON DELETE SET NULL;


--
-- Name: contacts_contact_merge_record fk_9cf7cbf731b2a36f; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact_merge_record
    ADD CONSTRAINT fk_9cf7cbf731b2a36f FOREIGN KEY (kept_contact_id) REFERENCES public.contacts_contact(id) ON DELETE SET NULL;


--
-- Name: contacts_contact_merge_record fk_9cf7cbf7c69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact_merge_record
    ADD CONSTRAINT fk_9cf7cbf7c69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: mailbox fk_a69fe20b9b6b5fba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mailbox
    ADD CONSTRAINT fk_a69fe20b9b6b5fba FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: calendar_event_occurrence fk_a77cfb6f71f7e88b; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_event_occurrence
    ADD CONSTRAINT fk_a77cfb6f71f7e88b FOREIGN KEY (event_id) REFERENCES public.calendar_event(id) ON DELETE CASCADE;


--
-- Name: calendar_event_occurrence fk_a77cfb6fa40a2c8; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_event_occurrence
    ADD CONSTRAINT fk_a77cfb6fa40a2c8 FOREIGN KEY (calendar_id) REFERENCES public.calendar(id) ON DELETE CASCADE;


--
-- Name: calendar_event_occurrence fk_a77cfb6fc69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_event_occurrence
    ADD CONSTRAINT fk_a77cfb6fc69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: account fk_account_gmail_collected_by; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account
    ADD CONSTRAINT fk_account_gmail_collected_by FOREIGN KEY (gmail_collected_by_id) REFERENCES public.account(id) ON DELETE SET NULL;


--
-- Name: address_key_binding fk_address_key_binding_key; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.address_key_binding
    ADD CONSTRAINT fk_address_key_binding_key FOREIGN KEY (address_key_id) REFERENCES public.address_key(id) ON DELETE CASCADE;


--
-- Name: address_key fk_address_key_user_key; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.address_key
    ADD CONSTRAINT fk_address_key_user_key FOREIGN KEY (user_key_id) REFERENCES public.user_key(id) ON DELETE CASCADE;


--
-- Name: address_key fk_address_key_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.address_key
    ADD CONSTRAINT fk_address_key_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: address_book fk_b6a973da9b6b5fba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.address_book
    ADD CONSTRAINT fk_b6a973da9b6b5fba FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: address_book fk_b6a973da9e82ddea; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.address_book
    ADD CONSTRAINT fk_b6a973da9e82ddea FOREIGN KEY (integration_id) REFERENCES public.integration(id) ON DELETE CASCADE;


--
-- Name: address_book fk_b6a973dac69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.address_book
    ADD CONSTRAINT fk_b6a973dac69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: message fk_b6bd307f66ec35cc; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message
    ADD CONSTRAINT fk_b6bd307f66ec35cc FOREIGN KEY (mailbox_id) REFERENCES public.mailbox(id) ON DELETE CASCADE;


--
-- Name: message fk_b6bd307f9b6b5fba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message
    ADD CONSTRAINT fk_b6bd307f9b6b5fba FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: message fk_b6bd307fc4918eee; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message
    ADD CONSTRAINT fk_b6bd307fc4918eee FOREIGN KEY (rule_builtin_rule_id) REFERENCES public.mail_rule(id) ON DELETE SET NULL;


--
-- Name: message fk_b6bd307fe2904019; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message
    ADD CONSTRAINT fk_b6bd307fe2904019 FOREIGN KEY (thread_id) REFERENCES public.message_thread(id) ON DELETE CASCADE;


--
-- Name: contacts_contact fk_c6caea654d474419; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact
    ADD CONSTRAINT fk_c6caea654d474419 FOREIGN KEY (address_book_id) REFERENCES public.address_book(id) ON DELETE CASCADE;


--
-- Name: contacts_contact fk_c6caea65c69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact
    ADD CONSTRAINT fk_c6caea65c69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: gmail_skipped_message fk_c72b91c59b6b5fba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.gmail_skipped_message
    ADD CONSTRAINT fk_c72b91c59b6b5fba FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: booking_page fk_c9b946ea40a2c8; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.booking_page
    ADD CONSTRAINT fk_c9b946ea40a2c8 FOREIGN KEY (calendar_id) REFERENCES public.calendar(id) ON DELETE CASCADE;


--
-- Name: booking_page fk_c9b946ec69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.booking_page
    ADD CONSTRAINT fk_c9b946ec69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: calendar_alert_delivery fk_calendar_alert_delivery_event; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_alert_delivery
    ADD CONSTRAINT fk_calendar_alert_delivery_event FOREIGN KEY (event_id) REFERENCES public.calendar_event(id) ON DELETE CASCADE;


--
-- Name: calendar_alert_delivery fk_calendar_alert_delivery_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.calendar_alert_delivery
    ADD CONSTRAINT fk_calendar_alert_delivery_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: category_report fk_category_report_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.category_report
    ADD CONSTRAINT fk_category_report_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: unified_inbox fk_cc75a559c69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.unified_inbox
    ADD CONSTRAINT fk_cc75a559c69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: contact_certificate fk_contact_certificate_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contact_certificate
    ADD CONSTRAINT fk_contact_certificate_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: contact_key fk_contact_key_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contact_key
    ADD CONSTRAINT fk_contact_key_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: background_job fk_d01abe64c69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.background_job
    ADD CONSTRAINT fk_d01abe64c69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: trusted_image_sender fk_d291d89bc69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trusted_image_sender
    ADD CONSTRAINT fk_d291d89bc69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: contacts_contact_email fk_db2535efe7a1254a; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact_email
    ADD CONSTRAINT fk_db2535efe7a1254a FOREIGN KEY (contact_id) REFERENCES public.contacts_contact(id) ON DELETE CASCADE;


--
-- Name: backfill_run fk_dd074a4b4da1e751; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.backfill_run
    ADD CONSTRAINT fk_dd074a4b4da1e751 FOREIGN KEY (requested_by_id) REFERENCES public."user"(id) ON DELETE SET NULL;


--
-- Name: message_part fk_e09aeb1f537a1329; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_part
    ADD CONSTRAINT fk_e09aeb1f537a1329 FOREIGN KEY (message_id) REFERENCES public.message(id) ON DELETE CASCADE;


--
-- Name: booking_page_calendar fk_e50fe6a656f826c4; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.booking_page_calendar
    ADD CONSTRAINT fk_e50fe6a656f826c4 FOREIGN KEY (booking_page_id) REFERENCES public.booking_page(id) ON DELETE CASCADE;


--
-- Name: booking_page_calendar fk_e50fe6a6a40a2c8; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.booking_page_calendar
    ADD CONSTRAINT fk_e50fe6a6a40a2c8 FOREIGN KEY (calendar_id) REFERENCES public.calendar(id) ON DELETE CASCADE;


--
-- Name: contacts_contact_relation fk_e771c2076d6c2dfa; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact_relation
    ADD CONSTRAINT fk_e771c2076d6c2dfa FOREIGN KEY (related_contact_id) REFERENCES public.contacts_contact(id) ON DELETE CASCADE;


--
-- Name: contacts_contact_relation fk_e771c207b5cbbc0f; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.contacts_contact_relation
    ADD CONSTRAINT fk_e771c207b5cbbc0f FOREIGN KEY (owner_contact_id) REFERENCES public.contacts_contact(id) ON DELETE CASCADE;


--
-- Name: label fk_ea750e8727aca70; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.label
    ADD CONSTRAINT fk_ea750e8727aca70 FOREIGN KEY (parent_id) REFERENCES public.label(id) ON DELETE CASCADE;


--
-- Name: label fk_ea750e8c69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.label
    ADD CONSTRAINT fk_ea750e8c69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: mail_rule fk_eba33fa59b6b5fba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mail_rule
    ADD CONSTRAINT fk_eba33fa59b6b5fba FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: mail_rule fk_eba33fa5c69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mail_rule
    ADD CONSTRAINT fk_eba33fa5c69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: label_binding fk_efd79e0c33b92f39; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.label_binding
    ADD CONSTRAINT fk_efd79e0c33b92f39 FOREIGN KEY (label_id) REFERENCES public.label(id) ON DELETE CASCADE;


--
-- Name: label_binding fk_efd79e0c66ec35cc; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.label_binding
    ADD CONSTRAINT fk_efd79e0c66ec35cc FOREIGN KEY (mailbox_id) REFERENCES public.mailbox(id) ON DELETE SET NULL;


--
-- Name: label_binding fk_efd79e0c9b6b5fba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.label_binding
    ADD CONSTRAINT fk_efd79e0c9b6b5fba FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: message_label fk_f101af0333b92f39; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_label
    ADD CONSTRAINT fk_f101af0333b92f39 FOREIGN KEY (label_id) REFERENCES public.label(id) ON DELETE CASCADE;


--
-- Name: message_label fk_f101af03537a1329; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_label
    ADD CONSTRAINT fk_f101af03537a1329 FOREIGN KEY (message_id) REFERENCES public.message(id) ON DELETE CASCADE;


--
-- Name: trusted_device fk_f37e8f7bc69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trusted_device
    ADD CONSTRAINT fk_f37e8f7bc69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: event_proposal fk_f9097da2537a1329; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.event_proposal
    ADD CONSTRAINT fk_f9097da2537a1329 FOREIGN KEY (message_id) REFERENCES public.message(id) ON DELETE CASCADE;


--
-- Name: event_proposal fk_f9097da2c69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.event_proposal
    ADD CONSTRAINT fk_f9097da2c69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: integration fk_fde96d9bc69d3fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.integration
    ADD CONSTRAINT fk_fde96d9bc69d3fb FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: inbox_category fk_inbox_category_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.inbox_category
    ADD CONSTRAINT fk_inbox_category_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: insight_report fk_insight_report_account; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.insight_report
    ADD CONSTRAINT fk_insight_report_account FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE SET NULL;


--
-- Name: insight_report fk_insight_report_message; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.insight_report
    ADD CONSTRAINT fk_insight_report_message FOREIGN KEY (message_id) REFERENCES public.message(id) ON DELETE SET NULL;


--
-- Name: insight_report fk_insight_report_reported_by; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.insight_report
    ADD CONSTRAINT fk_insight_report_reported_by FOREIGN KEY (reported_by_id) REFERENCES public."user"(id) ON DELETE SET NULL;


--
-- Name: key_publication fk_key_publication_address_key; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.key_publication
    ADD CONSTRAINT fk_key_publication_address_key FOREIGN KEY (address_key_id) REFERENCES public.address_key(id) ON DELETE CASCADE;


--
-- Name: mail_template fk_mail_template_account; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mail_template
    ADD CONSTRAINT fk_mail_template_account FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE SET NULL;


--
-- Name: mail_template fk_mail_template_folder; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mail_template
    ADD CONSTRAINT fk_mail_template_folder FOREIGN KEY (folder_id) REFERENCES public.template_folder(id) ON DELETE SET NULL;


--
-- Name: mail_template fk_mail_template_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mail_template
    ADD CONSTRAINT fk_mail_template_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: message_embedding fk_message_embedding_message; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_embedding
    ADD CONSTRAINT fk_message_embedding_message FOREIGN KEY (message_id) REFERENCES public.message(id) ON DELETE CASCADE;


--
-- Name: message fk_message_gmail_carrier_account; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message
    ADD CONSTRAINT fk_message_gmail_carrier_account FOREIGN KEY (gmail_carrier_account_id) REFERENCES public.account(id) ON DELETE SET NULL;


--
-- Name: message fk_message_rule_category; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message
    ADD CONSTRAINT fk_message_rule_category FOREIGN KEY (rule_category_id) REFERENCES public.inbox_category(id) ON DELETE SET NULL;


--
-- Name: message_thread fk_message_thread_user_category; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_thread
    ADD CONSTRAINT fk_message_thread_user_category FOREIGN KEY (user_category_id) REFERENCES public.inbox_category(id) ON DELETE SET NULL;


--
-- Name: message_translation fk_message_translation_message; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_translation
    ADD CONSTRAINT fk_message_translation_message FOREIGN KEY (message_id) REFERENCES public.message(id) ON DELETE CASCADE;


--
-- Name: push_delivery fk_push_delivery_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.push_delivery
    ADD CONSTRAINT fk_push_delivery_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: smime_certificate fk_smime_certificate_user_key; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.smime_certificate
    ADD CONSTRAINT fk_smime_certificate_user_key FOREIGN KEY (user_key_id) REFERENCES public.user_key(id) ON DELETE CASCADE;


--
-- Name: smime_certificate fk_smime_certificate_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.smime_certificate
    ADD CONSTRAINT fk_smime_certificate_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: task_alert_delivery fk_task_alert_delivery_task; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_alert_delivery
    ADD CONSTRAINT fk_task_alert_delivery_task FOREIGN KEY (task_id) REFERENCES public.task(id) ON DELETE CASCADE;


--
-- Name: task_alert_delivery fk_task_alert_delivery_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_alert_delivery
    ADD CONSTRAINT fk_task_alert_delivery_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: task_attachment fk_task_attachment_task; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_attachment
    ADD CONSTRAINT fk_task_attachment_task FOREIGN KEY (task_id) REFERENCES public.task(id) ON DELETE CASCADE;


--
-- Name: task_attachment fk_task_attachment_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_attachment
    ADD CONSTRAINT fk_task_attachment_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: task fk_task_list; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task
    ADD CONSTRAINT fk_task_list FOREIGN KEY (task_list_id) REFERENCES public.task_list(id) ON DELETE CASCADE;


--
-- Name: task_list fk_task_list_account; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_list
    ADD CONSTRAINT fk_task_list_account FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: task_list fk_task_list_integration; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_list
    ADD CONSTRAINT fk_task_list_integration FOREIGN KEY (integration_id) REFERENCES public.integration(id) ON DELETE CASCADE;


--
-- Name: task_list fk_task_list_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_list
    ADD CONSTRAINT fk_task_list_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: task fk_task_occurrence_of; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task
    ADD CONSTRAINT fk_task_occurrence_of FOREIGN KEY (occurrence_of_id) REFERENCES public.task(id) ON DELETE CASCADE;


--
-- Name: task fk_task_parent; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task
    ADD CONSTRAINT fk_task_parent FOREIGN KEY (parent_id) REFERENCES public.task(id) ON DELETE CASCADE;


--
-- Name: task fk_task_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task
    ADD CONSTRAINT fk_task_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: template_folder fk_template_folder_account; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.template_folder
    ADD CONSTRAINT fk_template_folder_account FOREIGN KEY (account_id) REFERENCES public.account(id) ON DELETE CASCADE;


--
-- Name: template_folder fk_template_folder_parent; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.template_folder
    ADD CONSTRAINT fk_template_folder_parent FOREIGN KEY (parent_id) REFERENCES public.template_folder(id) ON DELETE CASCADE;


--
-- Name: template_folder fk_template_folder_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.template_folder
    ADD CONSTRAINT fk_template_folder_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: thread_summary fk_thread_summary_thread; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.thread_summary
    ADD CONSTRAINT fk_thread_summary_thread FOREIGN KEY (thread_id) REFERENCES public.message_thread(id) ON DELETE CASCADE;


--
-- Name: user_key_copy fk_user_key_copy_key; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_key_copy
    ADD CONSTRAINT fk_user_key_copy_key FOREIGN KEY (user_key_id) REFERENCES public.user_key(id) ON DELETE CASCADE;


--
-- Name: user_key fk_user_key_usr; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_key
    ADD CONSTRAINT fk_user_key_usr FOREIGN KEY (usr_id) REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- PostgreSQL database dump complete
--

\unrestrict cfa1cw5niuiergsyD7G6cbNwkDWq42CfnPaDrD8nNgDwd7ex3qp6dbbHGAcvNLV

