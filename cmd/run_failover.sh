#!/bin/sh

VALKEY_DEFAULT_CONFIG_FILE="/etc/valkey/valkey.conf"
VALKEY_CONFIG_FILE="/tmp/valkey.conf"
ACL_CONFIG_FILE="/tmp/acl.conf"
ANNOUNCE_CONFIG_FILE="/data/announce.conf"
OPERATOR_PASSWORD_FILE="/account/password"
MASTER_ADDR_FILE="/tmp/master.addr"
TLS_DIR="/tls"

# This script is the first process of the container, and the kernel drops a signal such a process
# has no handler for. Without this one a container that is stopped before the server has started
# goes on, starts the server, and is killed when the whole grace period has passed. The shell
# handles a signal when the command in the foreground has ended, but `wait` ends with the signal.
# That is why the calls of the helper, which can take long, run in the background. The server
# handles the signal itself once it has taken over.
trap 'exit 143' TERM

# init valkey.config, ignore replica-priority and slave-priority
cat ${VALKEY_DEFAULT_CONFIG_FILE} | grep -vE "^(replica-priority|slave-priority)" > "$VALKEY_CONFIG_FILE"
# patch replica-priority to control failover order
echo "replica-priority $(($(echo $POD_NAME | grep -oE '[0-9]+$')+100))" >> ${VALKEY_CONFIG_FILE}

echo "masteruser \"${OPERATOR_USERNAME}\"" >> ${VALKEY_CONFIG_FILE}
password=$(cat ${OPERATOR_PASSWORD_FILE} 2>/dev/null)
if [ -n ${password} ]; then
    echo "masterauth \"${password}\"" >> ${VALKEY_CONFIG_FILE}
fi

# Handle sentinel monitoring policy
if [ "$MONITOR_POLICY" = "sentinel" ]; then
    ANNOUNCE_IP=""
    ANNOUNCE_PORT=""

    if [ -f "$ANNOUNCE_CONFIG_FILE" ]; then
        echo "" >> "$VALKEY_CONFIG_FILE"
        cat "$ANNOUNCE_CONFIG_FILE" >> "$VALKEY_CONFIG_FILE"

        ANNOUNCE_IP=$(grep 'announce-ip' "$ANNOUNCE_CONFIG_FILE" | awk '{print $2}')
        ANNOUNCE_PORT=$(grep 'announce-port' "$ANNOUNCE_CONFIG_FILE" | awk '{print $2}')
    fi
    
    echo "## check and do failover"
    # With sentinel nodes that do not answer, the lookup uses all of its time. It has to be over
    # before the startup probe ends the container, 120 s after the start at the earliest. On top
    # come up to 5 s for a connection attempt under way and 10 s for the questions to the data nodes.
    /opt/valkey-helper sentinel failover --escape "${ANNOUNCE_PORT}" --escape "${ANNOUNCE_IP}:${ANNOUNCE_PORT}" --escape "[${ANNOUNCE_IP}]:${ANNOUNCE_PORT}" --timeout 100 > "$MASTER_ADDR_FILE" &
    wait $!
    code=$?
    # 3 is sentinel.ExitCodeNoPrimary: another data node has the data and none is the master.
    # Started now, this node would be a master without that data. The startup probe will end this
    # container, and the lookup goes on in the next one. The container must not end by itself: the
    # kubelet sets its count of failed probes back only when the probe has ended a container. The
    # next one would have what is left of the time, and could be ended when it has just found the
    # master and loaded the data.
    if [ $code -eq 3 ]; then
        echo "## a data node has the data and none is the master, not starting as one"
        while :; do
            sleep 60 &
            wait $!
        done
    fi
    addr=$(cat "$MASTER_ADDR_FILE")
    if [ $code -eq 0 ] && [ -n "$addr" ]; then
        echo "## found current master: $addr"
        # Check if the address is IPv6 or IPv4
        if echo "$addr" | grep -q ']:'; then
            master=$(echo "$addr" | sed -n 's/\(\[.*\]\):\([0-9]*\)/\1/p' | tr -d '[]')
            masterPort=$(echo "$addr" | sed -n 's/\(\[.*\]\):\([0-9]*\)/\2/p')
        else
            master=$(echo "$addr" | cut -d ':' -f 1)
            masterPort=$(echo "$addr" | cut -d ':' -f 2)
        fi

        echo "## config $master $masterPort as my master"
        echo "" >> "$VALKEY_CONFIG_FILE"
        echo "slaveof $master $masterPort" >> "$VALKEY_CONFIG_FILE"
    fi
fi

# Set up listening IP based on preference
LISTEN="${POD_IP}"
# The loopback entry is bound as a literal, never as the local.inject alias the
# clients in this pod resolve through /etc/hosts: valkey-server picks a bind
# entry's address family by looking for a colon in it, so a hostname is always
# looked up as IPv4 and the server aborts with "Name has no usable address" when
# the alias behind it is ::1. The literal has to be the address the alias
# resolves to, or the probes and hooks that dial local.inject reach a port
# nothing listens on. builder.LocalhostAlias writes that alias from the same
# field, so the two mappings must stay in step: IPv6 -> ::1, anything else, the
# unset value included -> 127.0.0.1.
LOCALHOST="127.0.0.1"
if [ "${IP_FAMILY_PREFER}" = "IPv6" ]; then
    LOCALHOST="::1"
fi
if echo "${POD_IPS}" | grep -q ','; then
    POD_IPS_LIST=$(echo "${POD_IPS}" | tr ',' ' ')
    for ip in $POD_IPS_LIST; do
        if [ "$IP_FAMILY_PREFER" = "IPv6" ] && echo "$ip" | grep -q ':'; then
            LISTEN="$ip"
            break
        elif [ "$IP_FAMILY_PREFER" = "IPv4" ] && echo "$ip" | grep -q '\.'; then
            LISTEN="$ip"
            break
        fi
    done
fi
if [ "${LISTEN}" != "${POD_IP}" ]; then
    LISTEN="${LISTEN} ${POD_IP}"
fi
# Listne only to protocol matched IP
ARGS="--protected-mode no --bind $LISTEN $LOCALHOST"

# Add TLS arguments if TLS is enabled
if [ "$TLS_ENABLED" = "true" ]; then
    ARGS="${ARGS} --port 0 --tls-port 6379 --tls-replication yes --tls-cert-file ${TLS_DIR}/tls.crt --tls-key-file ${TLS_DIR}/tls.key --tls-ca-cert-file ${TLS_DIR}/ca.crt"
fi

ACL_ARGS=""
# when valkey acl supported, inject acl config
if [ -n "${ACL_CONFIGMAP_NAME}" ]; then
    echo "# Run: generate acl"
    /opt/valkey-helper helper generate acl --name "${ACL_CONFIGMAP_NAME}" --namespace "${NAMESPACE}" > "$ACL_CONFIG_FILE" &
    wait $! || exit 1
    ACL_ARGS="--aclfile $ACL_CONFIG_FILE"
fi

# Set permissions for configuration files
chmod 0600 "$VALKEY_CONFIG_FILE"
chmod 0600 "$ACL_CONFIG_FILE"

# Start valkey server with the constructed arguments
exec valkey-server "$VALKEY_CONFIG_FILE" $ACL_ARGS $ARGS $@
