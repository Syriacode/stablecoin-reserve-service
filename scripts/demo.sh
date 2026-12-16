# Helpers for the local demo. Load them with:  source scripts/demo.sh
export ETH_RPC_URL=http://127.0.0.1:8545
export ADMIN=0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266 # Anvil account 0
export ALICE=0x70997970C51812dc3A010C7d01b50e0d17dc79C8 # Anvil account 1
export TOKEN=0xe7f1725E7734CE288F8367e1Bb143E90bb3F0512 # the StableCoin proxy on a fresh Anvil

# tx "function(types)" args...   sends a transaction to the token as ADMIN
tx() { cast send "$TOKEN" "$@" --unlocked --from "$ADMIN" > /dev/null && echo "ok, block $(cast block-number)"; }

# bank <cents>   writes a fresh bank statement
bank() { echo "{\"balance_cents\": $1, \"as_of\": \"$(date -u +%Y-%m-%dT%H:%M:%SZ)\"}" > bank.json; }
